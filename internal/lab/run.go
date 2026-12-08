package lab

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

const composeProject = "lab"

// runRunner holds the state of an ongoing run.
type runRunner struct {
	lab     *Lab
	e       *Run
	upload  *Upload
	p       Params
	log     io.Writer
	outDir  string // dados/execucoes/<id>: preserved results
	workDir string // dados/trabalho/<id>: compose, .env and scenarios for this run
	codeDir string
	scenDir string

	appImg, seedImg, webImg string
	composeArgs             []string
	baseURL, healthURL      string
	lastK6Error             string

	// role (app, web, db, redis) → compose service; in project compose the
	// names are the developer's. labels: service → name in metrics and report.
	roles        map[string]string
	labels       map[string]string
	mainServices []string // started first, with --wait
	background   []string // workers and scheduler: started after migrations
	network      string   // k6 network
	// Start of the measured window of the current round: database log examples
	// from before it (warmup, restoration) are ignored.
	measureStart   time.Time
	collectionFile string
	collection     CollectionReport
	// filesSnapshot: the stored files (storage/app) were saved right after seeding and
	// are put back before each level, together with the database.
	filesSnapshot bool
}

// svc returns the service that fulfills the role (in the default environment, the name is the role itself).
func (c *runRunner) svc(role string) string {
	if s := c.roles[role]; s != "" {
		return s
	}
	return role
}

func (c *runRunner) label(service string) string {
	if r := c.labels[service]; r != "" {
		return r
	}
	return service
}

// runOrigin uses the reference chosen for this run, which may differ
// from the reference that created the upload reused by the same commit.
func runOrigin(e *Run, u *Upload) string {
	if e.Branch == "" || e.Commit == "" {
		return u.File
	}
	return e.Branch + "@" + e.Commit[:min(7, len(e.Commit))]
}

func (l *Lab) execute(ctx context.Context, e *Run, log io.Writer) error {
	upload, err := l.LoadUpload(e.Upload)
	if err != nil {
		return fmt.Errorf("os arquivos enviados (%s) não existem mais", e.Upload)
	}
	c := &runRunner{
		lab: l, e: e, upload: upload, p: e.Params, log: log,
		outDir:  l.RunDir(e.ID),
		workDir: filepath.Join(l.dataDir, "trabalho", e.ID),
		codeDir: filepath.Join(l.UploadDir(upload.ID), "codigo"),
	}
	c.scenDir = filepath.Join(c.workDir, "cenarios")
	if err := os.MkdirAll(c.workDir, 0o755); err != nil {
		return err
	}
	defer os.RemoveAll(c.workDir)

	fmt.Fprintf(log, "Execução %s: %s (%s), enviado por %s\n", e.ID, upload.Project, runOrigin(e, upload), e.Requester)

	fmt.Fprintf(log, "Peças: %s · %s\n", environmentName(c.p), c.p.DBName())
	if c.p.Variant != "" {
		fmt.Fprintf(log, "Variante %s (hipótese de ambiente não verificada pelo laboratório): %s\n", c.p.Variant, c.p.VariantNote)
	}

	c.advanceStep(stepBuild)
	buildFn := c.buildImages
	if c.p.Environment == EnvCompose {
		buildFn = c.buildCompose // generates compose first: the build is from compose itself
	}
	if err := buildFn(ctx); err != nil {
		return err
	}

	c.advanceStep(stepEnvironment)
	if c.composeArgs == nil {
		if err := c.prepareCompose(); err != nil {
			return err
		}
	}
	// Leftovers from an interrupted run (power outage, kill -9) would occupy ports and names.
	exec.Command("docker", "compose", "-p", composeProject, "down", "-v", "--remove-orphans").Run()
	defer c.teardown()
	c.stepMsg("Subindo %s (núcleos %s)", strings.Join(c.mainServices, ", "), c.lab.Config.TargetCPUs)
	if err := c.runCmd(ctx, "docker", c.compose(append([]string{"up", "-d", "--wait", "--wait-timeout", "300"}, c.mainServices...)...)...); err != nil {
		c.saveAppLogs()
		return fmt.Errorf("o ambiente não subiu: %w (veja o log abaixo)", err)
	}
	c.summarizeStep("No ar: %s · %s · núcleos %s", strings.Join(c.mainServices, ", "), c.partsDescription(), c.lab.Config.TargetCPUs)

	c.advanceStep(stepDatabase)
	dbStart := time.Now()
	if err := c.prepareDB(ctx); err != nil {
		c.saveAppLogs()
		return err
	}
	if services := c.backgroundServices(); len(services) > 0 {
		// Only after migrations: with DB queue, the worker needs the jobs table.
		c.stepMsg("Subindo workers da fila e agendador: %s", strings.Join(services, ", "))
		if err := c.runCmd(ctx, "docker", c.compose(append([]string{"up", "-d"}, services...)...)...); err != nil {
			return fmt.Errorf("os workers da fila não subiram: %w", err)
		}
	}
	if err := c.waitForHealth(ctx); err != nil {
		c.saveAppLogs()
		return err
	}
	c.recordEnvironment(ctx)
	if err := c.prepareScenarios(); err != nil {
		return err
	}
	if c.p.Warmup != "quente" {
		c.stepMsg("Aquecimento inicial: %s com %d usuário(s) por 15s (descartado; restauração reinicia o cache do banco)", c.p.Scenarios[0], min(2, c.p.Levels[0]))
		c.runK6(ctx, warmupLoad(c.p.Scenarios[0], c.p.Levels[0]), "")
	} else {
		c.stepMsg("Protocolo aquecido: cada nível será aquecido depois da restauração, antes de medir")
	}
	c.summarizeStep("%s · aquecimento: %s", c.prepDescription(time.Since(dbStart)), c.warmupSummary())

	i := stepFirstRound
	for _, scen := range c.p.RoundScenarios() {
		for _, n := range c.p.Levels {
			if err := ctx.Err(); err != nil {
				return err
			}
			c.advanceStep(i)
			if err := c.runRound(ctx, scen, n); err != nil {
				c.saveAppLogs()
				if partial, repErr := c.lab.GenerateReport(e, CountCPUs(c.lab.Config.GeneratorCPUs)); repErr == nil {
					e.Verdict = &partial.Verdict
				}
				return err
			}
			c.finishRound(i, scen, n)
			i++
		}
	}

	c.advanceStep(i)
	c.saveAppLogs()
	return c.generateReport()
}

func (c *runRunner) generateReport() error {
	rep, err := c.lab.GenerateReport(c.e, CountCPUs(c.lab.Config.GeneratorCPUs))
	if err != nil {
		return fmt.Errorf("relatório: %w", err)
	}
	c.e.Verdict = &rep.Verdict
	// The report step did its job either way: what failed was the collection of a round.
	c.summarizeStep("%s", rep.Verdict.Title)
	c.completeStep()
	if err := c.lab.Save(c.e); err != nil {
		return err
	}
	if rep.Incomplete {
		return fmt.Errorf("coleta incompleta; relatório das rodadas válidas preservado: %s", strings.Join(rep.CollectionFailures, "; "))
	}
	return nil
}

// completeStep marks the running step as completed.
func (c *runRunner) completeStep() {
	now := time.Now()
	for j := range c.e.Steps {
		if c.e.Steps[j].Status == StepRunning {
			c.e.Steps[j].Status, c.e.Steps[j].FinishedAt = StepOK, &now
		}
	}
}

// advanceStep completes the running step and starts step i.
func (c *runRunner) advanceStep(i int) {
	c.completeStep()
	now := time.Now()
	c.e.Steps[i].Status, c.e.Steps[i].StartedAt = StepRunning, &now
	fmt.Fprintf(c.log, "\n######## %s\n", c.e.Steps[i].Name)
	c.lab.Save(c.e)
}

// summarizeStep records the result of the running step, shown below it in the dashboard.
func (c *runRunner) summarizeStep(format string, args ...any) {
	for i := range c.e.Steps {
		if c.e.Steps[i].Status == StepRunning {
			c.e.Steps[i].Summary = fmt.Sprintf(format, args...)
			c.lab.Save(c.e)
			return
		}
	}
}

// finishRound reads the results of the finished round and attaches them to step i.
func (c *runRunner) finishRound(i int, scenario string, vus int) {
	dur := float64(parseSeconds(c.p.Duration) + c.p.Ramp)
	n, err := readLevel(c.outDir, c.p.RoundBase(scenario, vus), vus, dur, c.p.SteadyWindow(), c.p.Targets,
		runLimits(c.e, CountCPUs(c.lab.Config.GeneratorCPUs)), fpmProcesses(c.p))
	if err != nil || i >= len(c.e.Steps) {
		return
	}
	c.e.Steps[i].Round = summarizeLevel(n)
	c.lab.Save(c.e)
}

// partsDescription summarizes the parts that matter most for the result: DB, Redis and PHP processes.
func (c *runRunner) partsDescription() string {
	parts := []string{c.p.DBName()}
	if c.p.Redis {
		parts = append(parts, c.p.RedisName())
	}
	switch {
	case !c.p.customImage():
		parts = append(parts, fmt.Sprintf("PHP-FPM %d processos", c.fpmProcesses()))
	case c.upload.Detection.Apache && c.p.FPMProcesses > 0:
		parts = append(parts, fmt.Sprintf("Apache %d processos", c.p.FPMProcesses))
	case c.upload.Detection.Apache:
		parts = append(parts, "Apache com os processos da imagem")
	}
	return strings.Join(parts, " · ")
}

func (c *runRunner) prepDescription(d time.Duration) string {
	parts := []string{"migrations"}
	if c.p.Seeder != "" {
		parts = append(parts, "seeder "+c.p.Seeder)
	}
	if !c.isMySQLDB() {
		parts = append(parts, "ANALYZE")
	}
	if c.p.RestoreDB {
		parts = append(parts, "cópia para restaurar")
	}
	return strings.Join(parts, ", ") + " em " + d.Round(time.Second).String()
}

// warmupSummary reads the summary written by k6 during warmup (and deletes it: not a test result).
func (c *runRunner) warmupSummary() string {
	file := filepath.Join(c.outDir, "aquecimento-resumo.json")
	defer os.Remove(file)
	var r struct {
		Requests  int      `json:"requisicoes"`
		P95       float64  `json:"p95"`
		ErrorsPct float64  `json:"erros_pct"`
		ChecksPct *float64 `json:"checks_pct"`
	}
	b, err := os.ReadFile(file)
	if err != nil || json.Unmarshal(b, &r) != nil {
		return "sem resultado (veja o log)"
	}
	s := fmt.Sprintf("%d requisições, p95 %s, %s de falhas", r.Requests, fmtMs(r.P95), fmtPct(r.ErrorsPct))
	if r.ChecksPct != nil {
		s += ", " + fmtPct(*r.ChecksPct) + " das verificações"
	}
	return s
}

func (c *runRunner) stepMsg(format string, args ...any) {
	fmt.Fprintf(c.log, "\n==> %s %s\n", time.Now().Format("15:04:05"), fmt.Sprintf(format, args...))
}

// buildImages generates the images; cached by zip hash + PHP version.
func (c *runRunner) buildImages(ctx context.Context) error {
	// The default environment version enters the key: if the lab's Dockerfile/nginx
	// changes, images are rebuilt (only affected layers).
	tag := c.upload.Hash + "-php" + c.p.PHP + "-" + c.p.Base + "-" + c.lab.runtimeVersion
	variant := "fpm"
	if c.p.Base == "alpine" {
		variant = "fpm-alpine"
	}
	if c.p.Environment == EnvDockerfile {
		c.appImg = "lab-proprio:" + c.upload.Hash
		if imageExists(c.appImg) {
			c.stepMsg("Imagem %s já construída (mesmo zip)", c.appImg)
			c.summarizeStep("Imagem do Dockerfile do projeto reaproveitada (mesmo código)")
			return nil
		}
		c.stepMsg("Construindo com o Dockerfile do projeto")
		args := append([]string{"build", "-t", c.appImg}, c.proxyArgs()...)
		if err := c.runCmd(ctx, "docker", append(args, c.codeDir)...); err != nil {
			return fmt.Errorf("o build com o Dockerfile do projeto falhou: %w (veja o log)", err)
		}
		c.summarizeStep("Imagem construída com o Dockerfile do projeto")
		return nil
	}

	c.appImg, c.seedImg, c.webImg = "lab-app:"+tag, "lab-seed:"+tag, "lab-web:"+tag
	if imageExists(c.appImg) && imageExists(c.seedImg) && imageExists(c.webImg) {
		c.stepMsg("Imagens já construídas (mesmo zip e PHP %s)", c.p.PHP)
		c.summarizeStep("Imagens do ambiente padrão reaproveitadas (mesmo código e PHP %s)", c.p.PHP)
		return nil
	}
	laravelDir := filepath.Join(c.lab.runtimeDir, "laravel")
	for _, t := range []struct{ target, image string }{{"app", c.appImg}, {"seed", c.seedImg}, {"web", c.webImg}} {
		c.stepMsg("Construindo %s (PHP %s)", t.image, c.p.PHP)
		args := []string{"build", "--build-context", "lab=" + laravelDir, "-f", filepath.Join(laravelDir, "Dockerfile"),
			"--build-arg", "PHP=" + c.p.PHP, "--build-arg", "VARIANTE=" + variant, "--target", t.target, "-t", t.image}
		args = append(args, c.proxyArgs()...)
		if err := c.runCmd(ctx, "docker", append(args, c.codeDir)...); err != nil {
			return fmt.Errorf("o build falhou (%s): %w. Causas comuns: composer.lock incompatível com o PHP %s, npm run build com erro ou extensão PHP faltando; veja o log", t.target, err, c.p.PHP)
		}
	}
	c.summarizeStep("Imagens construídas: nginx + PHP-FPM %s", c.p.PHP)
	return nil
}

func (c *runRunner) proxyArgs() []string {
	if c.lab.Config.Proxy == "" {
		return nil
	}
	var args []string
	for _, k := range []string{"http_proxy", "https_proxy", "HTTP_PROXY", "HTTPS_PROXY"} {
		args = append(args, "--build-arg", k+"="+c.lab.Config.Proxy)
	}
	return args
}

func imageExists(img string) bool {
	return exec.Command("docker", "image", "inspect", img).Run() == nil
}

// dbEngine returns the engine for this run (old runs only had the upload's).
func (c *runRunner) dbEngine() string {
	if c.p.DB != "" {
		return c.p.DB
	}
	return c.upload.DB
}

func (c *runRunner) isMySQLDB() bool { return isMySQL(c.dbEngine()) }

// mysqlClient: MariaDB 11 images only include the mariadb* binary names.
func (c *runRunner) mysqlClient() (client, dump string) {
	if c.dbEngine() == "mariadb" {
		return "mariadb", "mariadb-dump"
	}
	return "mysql", "mysqldump"
}

func environmentName(p Params) string {
	switch p.Environment {
	case EnvDockerfile:
		return "Dockerfile do projeto"
	case EnvCompose:
		return "compose do projeto"
	}
	return "Laravel padrão (nginx + PHP-FPM " + p.PHP + ", " + map[string]string{"debian": "Debian", "alpine": "Alpine"}[p.Base] + ")"
}

// prepareCompose writes the application .env and the compose for the default environment or
// project Dockerfile (project compose is built in prepareProjectCompose).
func (c *runRunner) prepareCompose() error {
	c.stepMsg("Gerando .env e compose")
	if c.p.Environment == EnvDockerfile {
		scheme := "http"
		if c.p.HTTPS {
			scheme = "https"
		}
		c.baseURL = fmt.Sprintf("%s://app:%d", scheme, c.p.AppPort)
		c.healthURL = fmt.Sprintf("%s://127.0.0.1:%d", scheme, c.lab.Config.AppPort)
	} else {
		c.baseURL = "https://web"
		c.healthURL = fmt.Sprintf("https://127.0.0.1:%d", c.lab.Config.AppPort)
	}
	if _, err := c.writeAppEnv(); err != nil {
		return err
	}
	ini, err := c.writeIni()
	if err != nil {
		return err
	}
	apache, err := c.writeApache()
	if err != nil {
		return err
	}
	file := filepath.Join(c.workDir, "compose.json")
	if err := writeJSON(file, c.defaultCompose(ini, apache)); err != nil {
		return err
	}
	c.composeArgs = []string{"compose", "-p", composeProject, "-f", file}
	return nil
}

// writeAppEnv writes app.env (env_file for application services) and returns the variables.
func (c *runRunner) writeAppEnv() (map[string]string, error) {
	vars, order, warnings := c.appVars()
	for _, w := range warnings {
		fmt.Fprintln(c.log, "aviso:", w)
	}
	var env strings.Builder
	for _, k := range order {
		env.WriteString(k + "=" + quoteEnv(vars[k]) + "\n")
	}
	return vars, os.WriteFile(filepath.Join(c.workDir, "app.env"), []byte(env.String()), 0o600)
}

// writeApache writes the .conf with Apache processes when the application runs in a
// project php:*-apache image; returns the path ("" if not applicable).
func (c *runRunner) writeApache() (string, error) {
	content := c.p.apacheConf()
	if content == "" || !c.p.customImage() || !c.upload.Detection.Apache {
		return "", nil
	}
	file := filepath.Join(c.workDir, "apache-pecas.conf")
	return file, os.WriteFile(file, []byte(content), 0o644)
}

const apacheDest = "/etc/apache2/conf-enabled/zzz-lab-pecas.conf"

// writeIni writes mandatory diagnostics and optional php.ini tuning.
func (c *runRunner) writeIni() (string, error) {
	content := c.p.partsIni()
	if content == "" {
		return "", nil
	}
	file := filepath.Join(c.workDir, "php-pecas.ini")
	return file, os.WriteFile(file, []byte(content), 0o644)
}

// appVars starts from .env.example and overrides what the lab requires.
func (c *runRunner) appVars() (map[string]string, []string, []string) {
	vars, order, _ := readEnv(filepath.Join(c.codeDir, ".env.example"))
	if vars == nil {
		vars = map[string]string{}
	}
	// Resolves cross-variable references (VITE_APP_NAME="${APP_NAME}"). In a deploy
	// template (APP_LOCALE=${APP_LOCALE}, filled by CI), anything left without a value is
	// omitted: Laravel uses the config/ default instead of a literal "${...}" string.
	var omitted []string
	for _, k := range order {
		v := vars[k]
		if !strings.Contains(v, "$") {
			continue
		}
		delete(vars, k) // avoid self-reference
		if r := envsubst(v, vars); strings.TrimSpace(r) != "" {
			vars[k] = r
		} else {
			omitted = append(omitted, k)
		}
	}
	order = slices.DeleteFunc(order, func(k string) bool { return slices.Contains(omitted, k) })
	var warnings []string
	setVar := func(k, v string) {
		if _, ok := vars[k]; !ok {
			order = append(order, k)
		}
		vars[k] = v
	}

	key := make([]byte, 32)
	rand.Read(key)
	// MariaDB via mysql driver: the mariadb driver only exists starting in Laravel 11.
	conn, port := "mysql", "3306"
	if !c.isMySQLDB() {
		conn, port = "pgsql", "5432"
	}
	for _, kv := range [][2]string{
		{"APP_ENV", "production"}, {"APP_DEBUG", "false"},
		{"APP_KEY", "base64:" + base64.StdEncoding.EncodeToString(key)}, {"APP_URL", c.baseURL},
		{"LOG_CHANNEL", "stderr"}, {"LOG_LEVEL", "warning"},
		{"DB_CONNECTION", conn}, {"DB_HOST", c.svc("db")}, {"DB_PORT", port},
		{"DB_DATABASE", "app"}, {"DB_USERNAME", "app"}, {"DB_PASSWORD", "app"},
		{"MAIL_MAILER", "log"}, {"SESSION_SECURE_COOKIE", "false"},
		// Signal that this is the lab: load seeders may require LAB_CARGA=sim
		// as a safeguard against running in production.
		{"LAB_CARGA", "sim"},
	} {
		setVar(kv[0], kv[1])
	}
	switch vars["BROADCAST_CONNECTION"] + vars["BROADCAST_DRIVER"] {
	case "", "log", "null":
	default:
		setVar("BROADCAST_CONNECTION", "log")
		warnings = append(warnings, "broadcasting desligado (BROADCAST_CONNECTION=log): o laboratório não tem Pusher/Reverb")
	}
	if c.p.Redis {
		setVar("REDIS_HOST", c.svc("redis"))
		setVar("REDIS_PORT", "6379")
		setVar("REDIS_PASSWORD", "")
	} else {
		for _, k := range []string{"CACHE_STORE", "CACHE_DRIVER", "SESSION_DRIVER", "QUEUE_CONNECTION"} {
			if v := vars[k]; v == "redis" || v == "memcached" {
				setVar(k, "database")
				warnings = append(warnings, fmt.Sprintf("%s=%s trocado por database (Redis desligado no formulário)", k, v))
			}
		}
	}
	n := c.fpmProcesses()
	setVar("FPM_MAX_CHILDREN", strconv.Itoa(n))
	setVar("FPM_START_SERVERS", strconv.Itoa(max(2, n/4)))
	setVar("FPM_MIN_SPARE", strconv.Itoa(max(1, n/8)))
	setVar("FPM_MAX_SPARE", strconv.Itoa(max(2, n/2)))
	for k, v := range c.p.Variables {
		setVar(k, v)
	}
	// Diagnostic signals are mandatory, including when dashboard variables override
	// the application's environment.
	slow := strconv.Itoa(c.p.SlowSeconds())
	setVar("LAB_CARGA", "sim")
	setVar("FPM_SLOWLOG", slow+"s")
	setVar("LAB_CARGA_VIGIA", slow)
	// Only variables defined by neither the lab nor the dashboard are left out.
	omitted = slices.DeleteFunc(omitted, func(k string) bool { _, ok := vars[k]; return ok })
	if len(omitted) > 0 {
		warnings = append(warnings, "variáveis do .env.example sem valor (modelo de deploy), usando o padrão do config/: "+strings.Join(omitted, ", "))
	}
	return vars, order, warnings
}

func (c *runRunner) fpmProcesses() int { return fpmProcesses(c.p) }

// fpmProcesses: the configured value, or container memory divided by ~64 MB per process.
func fpmProcesses(p Params) int {
	if p.FPMProcesses > 0 {
		return p.FPMProcesses
	}
	return min(max(int(resourceBytes(p.AppMem)/(64<<20)), 4), 64)
}

func resourceBytes(s string) float64 {
	if s == "" {
		return 0
	}
	n, _ := strconv.ParseFloat(s[:len(s)-1], 64)
	if strings.HasSuffix(s, "g") {
		return n * (1 << 30)
	}
	return n * (1 << 20)
}

// quoteEnv uses single quotes (literal in compose env_file) whenever possible.
func quoteEnv(v string) string {
	if !strings.Contains(v, "'") {
		return "'" + v + "'"
	}
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, `$`, `$$`).Replace(v) + `"`
}

const (
	publicVolume  = "publico"
	publicDir     = "/var/www/html/public"
	storageVolume = "arquivos"
	storageDir    = "/var/www/html/storage/app"
	// filesBaseDir holds the copy of storageDir taken after seeding. It lives in the writable
	// layer of the app container (like the MySQL dump in the db container), outside every
	// shared volume: neither the application nor nginx can see or change it.
	filesBaseDir = "/tmp/lab-base-arquivos"
	// fpmUser is who PHP-FPM serves requests as in the lab's image (www.conf default).
	fpmUser = "www-data"
)

// defaultCompose builds the default environment (or the project Dockerfile environment) with the
// chosen parts, and records roles, labels and limits for each service.
func (c *runRunner) defaultCompose(ini, apache string) map[string]any {
	cpuset := c.lab.Config.TargetCPUs
	services := map[string]any{}
	c.roles, c.labels, c.background, c.network = map[string]string{}, map[string]string{}, nil, composeProject+"_default"
	c.e.Limits = map[string][2]float64{}
	measure := func(name, cpu, mem string) {
		c.labels[name] = name
		c.e.Limits[name] = [2]float64{parseCPU(cpu) * 100, resourceBytes(mem)}
	}

	db := c.p.dbService()
	applyLimits(db, c.p.DBCPU, c.p.DBMem, cpuset)
	services["db"] = db
	measure("db", c.p.DBCPU, c.p.DBMem)
	c.mainServices = []string{"db", "app"}
	deps := map[string]any{"db": map[string]any{"condition": "service_healthy"}}
	if c.p.Redis {
		r := c.p.redisService()
		applyLimits(r, c.p.RedisCPU, c.p.RedisMem, cpuset)
		services["redis"] = r
		measure("redis", c.p.RedisCPU, c.p.RedisMem)
		deps["redis"] = map[string]any{"condition": "service_healthy"}
		c.mainServices = append(c.mainServices, "redis")
	}
	var vols []any
	if ini != "" {
		vols = []any{ini + ":/usr/local/etc/php/conf.d/zzz-lab-pecas.ini:ro"}
	}
	// Default environment: nginx serves public/ from its own image, built before the seed,
	// and the seed runs in a one-off "seed" container. Volumes shared by every PHP container
	// make what the seeder writes visible to the application: public/ (e.g.
	// public/lab-carga/massa.json, also mounted in the web) and storage/app (documents in
	// the local and public disks; the web reads it through the public/storage link). The
	// first container to mount each volume fills it with the image's content; "down -v"
	// discards them with the run.
	sharedFiles := c.p.Environment != EnvDockerfile
	if sharedFiles {
		vols = append(vols, publicVolume+":"+publicDir, storageVolume+":"+storageDir)
	}
	php := func(image string) service {
		s := service{"image": image, "env_file": []string{"app.env"}, "depends_on": deps}
		if vols != nil {
			s["volumes"] = vols
		}
		return s
	}

	// Workers and scheduler share storage/app with PHP-FPM. As root (the image default) the
	// first directory they create (e.g. storage/app/private/pdfs) is closed to www-data and
	// the requests that write there answer 500. Only in the lab's image: a project image
	// brings its own users.
	asFPMUser := func(s service) {
		if !c.p.customImage() {
			s["user"] = fpmUser
		}
	}

	app := php(c.appImg)
	applyLimits(app, c.p.AppCPU, c.p.AppMem, cpuset)
	services["app"] = app
	measure("app", c.p.AppCPU, c.p.AppMem)
	if c.p.Environment == EnvDockerfile {
		app["ports"] = []string{fmt.Sprintf("127.0.0.1:%d:%d", c.lab.Config.AppPort, c.p.AppPort)}
		if apache != "" {
			app["volumes"] = append(append([]any{}, vols...), apache+":"+apacheDest+":ro")
		}
	} else {
		app["healthcheck"] = map[string]any{"test": []string{"CMD", "php", "-r", "exit(@fsockopen('127.0.0.1', 9000) ? 0 : 1);"}, "interval": "3s", "retries": 60}
		// PHP-FPM's slowlog reads the stack of the stuck process (ptrace), and the lab
		// reads /proc/<pid>/syscall of stuck processes: both need SYS_PTRACE.
		app["cap_add"] = []string{"SYS_PTRACE"}
		web := service{"image": c.webImg, "ports": []string{fmt.Sprintf("127.0.0.1:%d:443", c.lab.Config.AppPort)},
			"volumes":    []any{publicVolume + ":" + publicDir + ":ro", storageVolume + ":" + storageDir + ":ro"},
			"depends_on": map[string]any{"app": map[string]any{"condition": "service_healthy"}}}
		applyLimits(web, c.p.WebCPU, c.p.WebMem, cpuset)
		services["web"] = web
		measure("web", c.p.WebCPU, c.p.WebMem)
		c.mainServices = append(c.mainServices, "web")
		seed := php(c.seedImg)
		seed["profiles"] = []string{"seed"}
		seed["cpuset"] = cpuset
		services["seed"] = seed
	}
	if c.p.Worker {
		for i, wk := range c.p.Workers {
			s := php(c.appImg)
			s["command"] = []string{"php", "artisan", "queue:work", "--queue=" + wk.Queues, "--sleep=1", "--tries=3", "--timeout=60", "--max-time=3600"}
			s["restart"] = "unless-stopped"
			s["stop_signal"] = "SIGTERM" // project image may be php:*-apache (SIGWINCH)
			asFPMUser(s)
			applyLimits(s, wk.CPU, wk.Mem, cpuset)
			services[wk.Service(i)] = s
			measure(wk.Service(i), wk.CPU, wk.Mem)
			c.background = append(c.background, wk.Service(i))
		}
	}
	if c.p.Scheduler {
		s := php(c.appImg)
		s["command"] = []string{"php", "artisan", "schedule:work"}
		s["restart"] = "unless-stopped"
		s["stop_signal"] = "SIGTERM"
		asFPMUser(s)
		applyLimits(s, "0.25", "256m", cpuset)
		services["agendador"] = s
		measure("agendador", "0.25", "256m")
		c.background = append(c.background, "agendador")
	}
	doc := map[string]any{"name": composeProject, "services": services}
	if sharedFiles {
		doc["volumes"] = map[string]any{publicVolume: map[string]any{}, storageVolume: map[string]any{}}
	}
	return doc
}

// backgroundServices are queue workers and scheduler, started after migrations.
func (c *runRunner) backgroundServices() []string { return c.background }

func (c *runRunner) k6Network() string {
	if c.network != "" {
		return c.network
	}
	return composeProject + "_default"
}

func (c *runRunner) compose(args ...string) []string {
	return append(append([]string{}, c.composeArgs...), args...)
}

func (c *runRunner) command(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), "DOCKER_BUILDKIT=1")
	cmd.Dir = c.workDir
	cmd.Stdout, cmd.Stderr = c.log, c.log
	cmd.WaitDelay = 10 * time.Second
	return cmd
}

func (c *runRunner) runCmd(ctx context.Context, name string, args ...string) error {
	return c.command(ctx, name, args...).Run()
}

func (c *runRunner) outputFrom(ctx context.Context, name string, args ...string) (string, error) {
	cmd := c.command(ctx, name, args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	err := cmd.Run()
	return out.String(), err
}

// artisan runs a Laravel command inside the application container.
func (c *runRunner) artisan(ctx context.Context, args ...string) error {
	return c.runLaravel(ctx, c.compose(append([]string{"exec", "-T", c.svc("app"), "php", "artisan"}, args...)...)...)
}

// runLaravel runs a docker command and, on failure, returns the Laravel exception
// message instead of just "exit status 1".
func (c *runRunner) runLaravel(ctx context.Context, args ...string) error {
	var out bytes.Buffer
	cmd := c.command(ctx, "docker", args...)
	cmd.Stdout, cmd.Stderr = io.MultiWriter(c.log, &out), io.MultiWriter(c.log, &out)
	err := cmd.Run()
	if err != nil {
		if msg := laravelError(out.String()); msg != "" {
			return errors.New(msg)
		}
	}
	return err
}

var (
	reLaravelLogError     = regexp.MustCompile(`\.(?:ERROR|CRITICAL|EMERGENCY): (.+?) \{"(?:exception|userId)"`)
	reLaravelConsoleError = regexp.MustCompile(`(?m)^\s+([A-Za-z\\]+(?:Exception|Error))\s*\n\s*\n\s+(.+)$`)
)

// laravelError extracts the last exception message, from the log (stderr) or the artisan console.
func laravelError(out string) string {
	if m := reLaravelLogError.FindAllStringSubmatch(out, -1); m != nil {
		return truncate(m[len(m)-1][1], 400)
	}
	if m := reLaravelConsoleError.FindAllStringSubmatch(out, -1); m != nil {
		u := m[len(m)-1]
		return truncate(u[1]+": "+strings.TrimSpace(u[2]), 400)
	}
	return ""
}

// prepareDB runs migrations and seeder and takes the DB "snapshot" that is
// restored before each load level.
func (c *runRunner) prepareDB(ctx context.Context) error {
	c.stepMsg("php artisan migrate --force")
	if err := c.artisan(ctx, "migrate", "--force"); err != nil {
		return fmt.Errorf("as migrations falharam: %w", err)
	}
	if c.p.Seeder != "" {
		c.stepMsg("php artisan db:seed --class=%s", c.p.Seeder)
		args := []string{"php", "artisan", "db:seed", "--class=" + c.p.Seeder, "--force"}
		var err error
		if c.p.customImage() {
			err = c.artisan(ctx, args[2:]...)
		} else {
			err = c.runLaravel(ctx, c.compose(append([]string{"run", "--rm", "seed"}, args...)...)...)
			if err == nil {
				// The seed container runs as root; PHP-FPM (www-data) must still be able to
				// write next to the files it created (uploads in the same folders).
				if err := c.runCmd(ctx, "docker", c.compose("exec", "-T", c.svc("app"), "chown", "-R", "www-data:www-data", storageDir)...); err != nil {
					fmt.Fprintf(c.log, "aviso: não foi possível passar %s para o www-data: %v\n", storageDir, err)
				}
			}
		}
		if err != nil {
			hint := ""
			if c.p.customImage() {
				hint = " Se o erro for de classe Faker não encontrada, a imagem do projeto foi construída sem as dependências de dev; use o ambiente padrão."
			}
			return fmt.Errorf("o seeder %s falhou: %w%s", c.p.Seeder, err, hint)
		}
	}
	// Just like deploy. In the default environment the entrypoint already ran, but before migrations.
	c.stepMsg("php artisan optimize")
	if err := c.artisan(ctx, "optimize"); err != nil {
		fmt.Fprintln(c.log, "aviso: 'php artisan optimize' falhou; seguindo sem cache")
	}
	if c.isMySQLDB() {
		c.stepMsg("Atualizando as estatísticas do MySQL (ANALYZE TABLE)")
		var tables []string
		c.mysql(ctx, "SELECT table_name FROM information_schema.tables WHERE table_schema = 'app' AND table_type = 'BASE TABLE'", func(t string) {
			if t = strings.TrimSpace(t); t != "" {
				tables = append(tables, "`"+t+"`")
			}
		})
		if len(tables) > 0 {
			c.mysql(ctx, "USE app; ANALYZE NO_WRITE_TO_BINLOG TABLE "+strings.Join(tables, ", "), nil)
		}
	} else {
		// Seeding just changed data distribution. Without statistics, the
		// planner might pick a bad plan that would be copied to lab_base.
		c.stepMsg("Atualizando as estatísticas do PostgreSQL (ANALYZE)")
		if _, err := c.psql(ctx, "app", "ANALYZE"); err != nil {
			return fmt.Errorf("não foi possível atualizar as estatísticas do PostgreSQL: %w", err)
		}
	}
	if !c.p.RestoreDB {
		return nil
	}
	c.snapshotFiles(ctx)
	c.stepMsg("Guardando o estado do banco para restaurar antes de cada nível")
	if c.isMySQLDB() {
		_, dump := c.mysqlClient()
		return c.runCmd(ctx, "docker", c.compose("exec", "-T", "-e", "MYSQL_PWD=root", c.svc("db"), "sh", "-c",
			dump+" -uroot --single-transaction --routines --triggers --add-drop-table app > /tmp/lab-base.sql")...)
	}
	c.psql(ctx, "app", "CREATE EXTENSION IF NOT EXISTS pg_stat_statements")
	var err error
	for attempt := 0; attempt < 5; attempt++ {
		_, err = c.psql(ctx, "postgres",
			"SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = 'app' AND pid <> pg_backend_pid()",
			"CREATE DATABASE lab_base TEMPLATE app")
		if err == nil {
			return nil
		}
		time.Sleep(time.Second)
	}
	return fmt.Errorf("não foi possível copiar o banco: %w", err)
}

// managesFiles reports whether the lab owns the application's stored files: only in its
// standard environment, where storage/app is the shared "arquivos" volume. A project
// image or compose brings its own storage and keeps today's behavior.
func (c *runRunner) managesFiles() bool { return !c.p.customImage() }

// snapshotFiles saves storage/app at the same moment as the database snapshot (after the
// seeder and the chown to www-data), so every level starts from the same database and
// the same files. Without it, what the application deletes in one level (e.g. superseded
// documents) is missing in the next, whose restored database still points to them, and
// what it uploads accumulates.
//
// It is a real copy (cp -a), not hardlinks (cp -al): a hardlink shares the inode, and
// Laravel/Flysystem overwrites an existing file in place (file_put_contents truncates and
// writes the same inode), which would silently change the snapshot too. cp -a keeps
// owner, mode, times and the hardlinks among the copied files, so the seeder's many links
// to a few base files cost one copy each. Only coreutils/find, present in the image.
// Failure is not fatal: the run goes on restoring only the database, as before.
func (c *runRunner) snapshotFiles(ctx context.Context) {
	c.filesSnapshot = false
	if !c.managesFiles() {
		return
	}
	c.stepMsg("Guardando os arquivos da aplicação para restaurar antes de cada nível")
	script := fmt.Sprintf("set -e; rm -rf %[1]s; cp -a %[2]s/. %[1]s", filesBaseDir, storageDir)
	if err := c.runCmd(ctx, "docker", c.compose("exec", "-T", c.svc("app"), "sh", "-c", script)...); err != nil {
		fmt.Fprintf(c.log, "aviso: não foi possível guardar os arquivos de %s; os níveis seguintes só restauram o banco e podem herdar arquivos apagados ou enviados antes: %v\n", storageDir, err)
		return
	}
	c.filesSnapshot = true
}

// restoreFiles puts storage/app back to the snapshot: empties it (the mount point stays)
// and copies the snapshot over, preserving owner (www-data), mode, times and hardlinks.
// Runs as root, like the snapshot.
func (c *runRunner) restoreFiles(ctx context.Context) error {
	script := fmt.Sprintf("set -e; find %[2]s -mindepth 1 -delete; cp -a %[1]s/. %[2]s", filesBaseDir, storageDir)
	return c.runCmd(ctx, "docker", c.compose("exec", "-T", c.svc("app"), "sh", "-c", script)...)
}

func (c *runRunner) restoreDB(ctx context.Context) error {
	if c.p.Redis {
		c.outputFrom(ctx, "docker", c.compose("exec", "-T", c.svc("redis"), "sh", "-c", "redis-cli FLUSHALL || valkey-cli FLUSHALL")...)
	}
	if c.isMySQLDB() {
		client, _ := c.mysqlClient()
		return c.runCmd(ctx, "docker", c.compose("exec", "-T", "-e", "MYSQL_PWD=root", c.svc("db"), "sh", "-c",
			client+" -uroot app < /tmp/lab-base.sql")...)
	}
	if _, err := c.psql(ctx, "postgres", "DROP DATABASE app WITH (FORCE)", "CREATE DATABASE app TEMPLATE lab_base"); err != nil {
		return err
	}
	// Copying generates lots of WAL; without CHECKPOINT now, PostgreSQL writes everything to
	// disk during the first seconds of the round and queries wait on I/O (stalls of
	// several seconds with idle CPU, almost all falling on login).
	_, err := c.psql(ctx, "postgres", "CHECKPOINT")
	return err
}

// psql runs commands in PostgreSQL and returns the output (unaligned, tab-separated).
func (c *runRunner) psql(ctx context.Context, db string, sqls ...string) (string, error) {
	args := []string{"exec", "-T", c.svc("db"), "psql", "-U", "app", "-d", db, "-v", "ON_ERROR_STOP=1", "-At", "-F", "\t"}
	for _, s := range sqls {
		args = append(args, "-c", s)
	}
	return c.outputFrom(ctx, "docker", c.compose(args...)...)
}

func (c *runRunner) waitForHealth(ctx context.Context) error {
	c.stepMsg("Verificando se a aplicação responde")
	client := &http.Client{Timeout: 10 * time.Second,
		Transport:     &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	deadline := time.Now().Add(2 * time.Minute)
	last := ""
	for time.Now().Before(deadline) {
		// /up exists in Laravel 11+; in earlier versions, the home page.
		for _, path := range []string{"/up", "/"} {
			r, err := client.Get(c.healthURL + path)
			if err != nil {
				last = err.Error()
				continue
			}
			r.Body.Close()
			last = fmt.Sprintf("%s respondeu %d", path, r.StatusCode)
			if r.StatusCode < 400 {
				fmt.Fprintln(c.log, last)
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	return fmt.Errorf("a aplicação não respondeu com sucesso em 2 minutos (último: %s); veja o log da aplicação abaixo", last)
}

func (c *runRunner) recordEnvironment(ctx context.Context) {
	env := map[string]string{
		"host":         hostname(),
		"cpus_host":    strconv.Itoa(runtime.NumCPU()),
		"memoria_host": hostMemory(),
		"cpus_alvo":    c.lab.Config.TargetCPUs,
		"cpus_gerador": c.lab.Config.GeneratorCPUs,
		"k6":           c.lab.Config.K6Image,
		"fpm":          strconv.Itoa(c.fpmProcesses()),
	}
	env["imagem"] = environmentName(c.p)
	env["banco"] = c.p.DBName()
	if c.p.Redis {
		env["redis"] = c.p.RedisName()
	}
	if c.p.customImage() {
		delete(env, "fpm")
		if c.upload.Detection.Apache {
			env["apache"] = "processos da imagem"
			if c.p.FPMProcesses > 0 {
				env["apache"] = fmt.Sprintf("%d processos", c.p.FPMProcesses)
			}
			if c.p.NoKeepAlive {
				env["apache"] += ", sem KeepAlive"
			}
		}
	}
	if out, err := c.outputFrom(ctx, "docker", c.compose("exec", "-T", c.svc("app"), "php", "-r",
		`echo PHP_VERSION, " ", (function_exists("opcache_get_status") && ini_get("opcache.enable")) ? "ligado" : "desligado";`)...); err == nil {
		if v, op, ok := strings.Cut(strings.TrimSpace(out), " "); ok {
			env["php"], env["opcache"] = v, op
		}
	}
	c.e.Environment = env
	c.lab.Save(c.e)
}

func hostname() string {
	h, _ := os.Hostname()
	return h
}

func hostMemory() string {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return "?"
	}
	var kb int64
	fmt.Sscanf(strings.SplitN(string(b), "\n", 2)[0], "MemTotal: %d kB", &kb)
	return fmt.Sprintf("%.1f GiB", float64(kb)/1024/1024)
}

func (c *runRunner) containerID(ctx context.Context, service string) string {
	out, _ := c.outputFrom(ctx, "docker", c.compose("ps", "-q", service)...)
	return strings.TrimSpace(out)
}

// prepareScenarios copies the scenarios and generates, for each one, the wrapper that fixes
// the load (users and duration come from the dashboard, not the script).
func (c *runRunner) prepareScenarios() error {
	return copyDir(filepath.Join(c.lab.UploadDir(c.upload.ID), "cenarios"), c.scenDir)
}

// k6Load is what one k6 run executes.
type k6Load struct {
	Flows    []string // scenarios run at the same time: a single one, except in misto and chegadas
	VUs      []int    // users of each flow; in chegadas, people per minute of each flow
	Duration string
	Ramp     int  // seconds of gradual ramp-up before the constant load
	Spike    bool // pico profile: base load, sudden surge to the level, back to the base
	// chegadas profile: VUs are arrival rates and Situation shapes them.
	Arrivals  bool
	Situation string
}

// description is the log line that opens a measured round.
func (l k6Load) description() string {
	total, parts := 0, make([]string, len(l.Flows))
	for i, f := range l.Flows {
		total += l.VUs[i]
		parts[i] = fmt.Sprintf("%s com %d", f, l.VUs[i])
	}
	switch {
	case l.Arrivals:
		return fmt.Sprintf("Pessoas por minuto (%s): %d chegando por minuto durante %s, divididas em %s",
			SituationNames[l.Situation], total, l.Duration, strings.Join(parts, ", "))
	case len(l.Flows) > 1:
		return fmt.Sprintf("Perfil misto: %d usuário(s) simultâneo(s) por %s, ao mesmo tempo em %s", total, l.Duration, strings.Join(parts, ", "))
	case l.Spike:
		return fmt.Sprintf("Cenário %s em pico por %s: base de %d%% dos usuários, salto para %d e volta à base", l.Flows[0], l.Duration, spikeBasePct, l.VUs[0])
	}
	return fmt.Sprintf("Cenário %s com %d usuário(s) simultâneo(s) por %s", l.Flows[0], l.VUs[0], l.Duration)
}

// warmupLoad is the short warmup outside measurement: up to 2 users, no ramp-up.
func warmupLoad(scenario string, vus int) k6Load {
	return k6Load{Flows: []string{scenario}, VUs: []int{min(2, vus)}, Duration: "15s"}
}

// roundLoad is the measured load of a round, following the load profile.
func (c *runRunner) roundLoad(scenario string, vus int) k6Load {
	l := k6Load{Flows: []string{scenario}, VUs: []int{vus}, Duration: c.p.Duration, Ramp: c.p.Ramp,
		Spike: c.p.LoadProfile() == ProfileSpike}
	switch c.p.LoadProfile() {
	case ProfileMixed:
		l.Flows, l.VUs = c.p.Scenarios, c.p.SplitByWeight(vus)
	case ProfileArrivals:
		l.Flows, l.VUs, l.Arrivals, l.Situation = c.p.Scenarios, c.p.SplitByWeight(vus), true, c.p.Situation
		if l.Situation == "" {
			l.Situation = SituationNormal
		}
	}
	return l
}

// executor is the k6 executor of one flow; exec names the function in multi-flow scripts,
// where every flow ramps up (even with a single user) so that all of them end together.
func executor(vus int, duration string, ramp int, spike bool, exec string) string {
	if exec != "" {
		exec = fmt.Sprintf("exec: '%s', ", exec)
	}
	if spike {
		return fmt.Sprintf("{ %sexecutor: 'ramping-vus', %s, gracefulRampDown: '30s' }", exec, spikeStages(vus, parseSeconds(duration), ramp))
	}
	// Gradual ramp-up: users enter over "ramp" seconds (logins and
	// initial screens spread out, as in real life) and the load stays constant.
	if ramp > 0 && (vus > 1 || exec != "") {
		return fmt.Sprintf("{ %sexecutor: 'ramping-vus', startVUs: 1, stages: [{ duration: '%ds', target: %d }, { duration: '%s', target: %d }], gracefulRampDown: '30s' }",
			exec, ramp, vus, duration, vus)
	}
	return fmt.Sprintf("{ %sexecutor: 'constant-vus', vus: %d, duration: '%s', gracefulStop: '30s' }", exec, vus, duration)
}

// spikeStages: ramp-up to the base load (spikeBasePct of the level), base for a third of
// the duration, jump to the level in spikeJumpSec, level for another third, back to the
// base for the rest. Total time is ramp + duration, like the other profiles.
func spikeStages(vus, duration, ramp int) string {
	base := spikeBase(vus)
	third := duration / 3
	type stage struct{ sec, target int }
	stages := []stage{{ramp, base}, {third, base}, {spikeJumpSec, vus}, {third - spikeJumpSec, vus},
		{spikeJumpSec, base}, {duration - 2*third - spikeJumpSec, base}}
	start := base
	if ramp > 0 {
		start = 1
	}
	parts := []string{}
	for _, st := range stages {
		if st.sec > 0 {
			parts = append(parts, fmt.Sprintf("{ duration: '%ds', target: %d }", st.sec, st.target))
		}
	}
	return fmt.Sprintf("startVUs: %d, stages: [%s]", start, strings.Join(parts, ", "))
}

// spikeBase is the load before a surge: spikeBasePct of the level, at least 1.
func spikeBase(level int) int { return max(1, (level*spikeBasePct+50)/100) }

// arrivalPhase is one k6 scenario of a flow in the chegadas profile.
type arrivalPhase struct {
	suffix    string // appended to the k6 scenario name
	tag       string // value of the "fase" tag (empty: no tag)
	startSec  int
	startRate int
	stages    [][2]int // {seconds, people per minute}
}

// arrivalPhases shapes the arrival rate of one flow (rate people/min) over ramp + duration
// seconds, following the situation. Stages of 0 s are left out.
func arrivalPhases(rate, duration, ramp int, situation string) []arrivalPhase {
	start := func(target int) int {
		if ramp > 0 {
			return 0 // the ramp-up starts from nobody arriving
		}
		return target
	}
	third := duration / 3
	switch situation {
	case SituationOpening:
		base := spikeBase(rate)
		return []arrivalPhase{{startRate: start(base),
			stages: [][2]int{{ramp, base}, {third, base}, {spikeJumpSec, rate}, {duration - third - spikeJumpSec, rate}}}}
	case SituationOverload:
		return []arrivalPhase{
			{suffix: "_antes", tag: "antes", startRate: start(rate), stages: [][2]int{{ramp, rate}, {third, rate}}},
			{suffix: "_sobrecarga", tag: "sobrecarga", startSec: ramp + third, startRate: 2 * rate, stages: [][2]int{{third, 2 * rate}}},
			{suffix: "_recuperacao", tag: "recuperacao", startSec: ramp + 2*third, startRate: rate, stages: [][2]int{{duration - 2*third, rate}}},
		}
	}
	// normal and hora: ramp-up, then the level for the whole round.
	return []arrivalPhase{{startRate: start(rate), stages: [][2]int{{ramp, rate}, {duration, rate}}}}
}

// arrivalVUs: VUs pre-allocated and maximum for a flow whose peak is rate people/min.
func arrivalVUs(rate int) (pre, maxVUs int) {
	maxVUs = min(arrivalMaxVUsPerFlow, max(10, (rate*arrivalMaxJourneySec+59)/60))
	pre = min(maxVUs, max(1, (rate*arrivalTypicalJourneySec+59)/60))
	return pre, maxVUs
}

// arrivalScenarios are the k6 scenarios of one flow in the chegadas profile: the
// ramping-arrival-rate executor starts one iteration (one person's whole journey) at
// the rate, in people per minute, whether or not the previous ones have finished.
func arrivalScenarios(name, exec string, rate, duration, ramp int, situation string) []string {
	phases := arrivalPhases(rate, duration, ramp, situation)
	peak := 0
	for _, ph := range phases {
		for _, st := range ph.stages {
			peak = max(peak, st[1])
		}
	}
	pre, maxVUs := arrivalVUs(peak)
	var out []string
	for _, ph := range phases {
		key, _ := json.Marshal(name + ph.suffix)
		var stages []string
		for _, st := range ph.stages {
			if st[0] > 0 {
				stages = append(stages, fmt.Sprintf("{ duration: '%ds', target: %d }", st[0], st[1]))
			}
		}
		extra := ""
		if ph.startSec > 0 {
			extra += fmt.Sprintf(", startTime: '%ds'", ph.startSec)
		}
		if ph.tag != "" {
			extra += fmt.Sprintf(", tags: { fase: '%s' }", ph.tag)
		}
		out = append(out, fmt.Sprintf("%s: { exec: '%s', executor: 'ramping-arrival-rate', timeUnit: '1m', startRate: %d, preAllocatedVUs: %d, maxVUs: %d, stages: [%s], gracefulStop: '60s'%s }",
			key, exec, ph.startRate, pre, maxVUs, strings.Join(stages, ", "), extra))
	}
	return out
}

// phaseThresholds force k6 to compute the per-phase submetrics read by handleSummary;
// they always pass (a failing threshold would mark the generator as failed).
// dropped_iterations only carries the scenario tag, not "fase": the report counts it
// per phase by the scenario name suffix.
func phaseThresholds(situation string) string {
	if situation != SituationOverload {
		return "{}"
	}
	var parts []string
	for _, ph := range OverloadPhases {
		parts = append(parts,
			fmt.Sprintf("'http_req_duration{fase:%s}': ['max>=0']", ph),
			fmt.Sprintf("'http_req_failed{fase:%s}': ['rate>=0']", ph),
			fmt.Sprintf("'http_reqs{fase:%s}': ['count>=0']", ph))
	}
	return "{\n        " + strings.Join(parts, ",\n        ") + ",\n    }"
}

// nonIdentifier: characters a scenario name cannot bring into a JS function name;
// nonScenarioName: into a k6 scenario name (letters, digits, _ and -).
var (
	nonIdentifier   = regexp.MustCompile(`[^A-Za-z0-9_]`)
	nonScenarioName = regexp.MustCompile(`[^A-Za-z0-9_-]`)
)

// wrapperTail is the end of every wrapper: load options and the round summary.
// %[1]s: k6 scenarios; %[2]s: summary file in /resultados; %[3]s: thresholds.
// The summary has the people k6 could not start (dropped_iterations: "pessoas sem
// atendimento") and, in the sobrecarga situation, p95 and errors of each phase.
const wrapperTail = `export const options = Object.assign(base, {
    scenarios: %[1]s,
    thresholds: %[3]s,
    summaryTrendStats: ['avg', 'med', 'p(95)', 'p(99)', 'max'],
    // URL completa cria uma série por protocolo, filtro e token.
    systemTags: ['method', 'name', 'status', 'expected_response', 'check', 'group', 'scenario', 'error_code'],
});

export function handleSummary(data) {
    const m = data.metrics, d = m.http_req_duration ? m.http_req_duration.values : {};
    const pct = (r) => (r === undefined ? '-' : (r * 100).toFixed(1) + '%%');
    const json = {
        requisicoes: m.http_reqs ? m.http_reqs.values.count : 0, req_s: m.http_reqs ? m.http_reqs.values.rate : 0,
        p50: d.med || 0, p95: d['p(95)'] || 0, max: d.max || 0,
        erros_pct: m.http_req_failed ? m.http_req_failed.values.rate * 100 : 0,
        checks_pct: m.checks ? m.checks.values.rate * 100 : null,
        sem_atendimento: m.dropped_iterations ? m.dropped_iterations.values.count : 0,
    };
    const fases = {};
    for (const f of ['antes', 'sobrecarga', 'recuperacao']) {
        const t = m['http_req_duration{fase:' + f + '}'];
        if (!t) continue;
        const e = m['http_req_failed{fase:' + f + '}'], r = m['http_reqs{fase:' + f + '}'];
        fases[f] = { requisicoes: r ? r.values.count : 0, p95: t.values['p(95)'] || 0, erros_pct: e ? e.values.rate * 100 : 0 };
    }
    if (Object.keys(fases).length) json.fases = fases;
    return { '/resultados/%[2]s': JSON.stringify(json), stdout: '\n' + [
        'requisições: ' + (m.http_reqs ? m.http_reqs.values.count : 0) + ' (' + (m.http_reqs ? m.http_reqs.values.rate.toFixed(1) : 0) + '/s)',
        'p50 ' + Math.round(d.med || 0) + ' ms · p95 ' + Math.round(d['p(95)'] || 0) + ' ms · máx ' + Math.round(d.max || 0) + ' ms',
        'falhas HTTP: ' + pct(m.http_req_failed && m.http_req_failed.values.rate) + ' · checks ok: ' + pct(m.checks && m.checks.values.rate),
    ].join('\n') + '\n' };
}
`

// loadKeys are removed from the scenario options: the load comes from the dashboard.
const loadKeys = `for (const k of ['vus', 'duration', 'iterations', 'stages', 'scenarios', 'thresholds']) delete base[k];`

// wrapper generates the script that fixes the load; the round summary also goes to
// /resultados/<summary> (JSON), read by the lab.
func (c *runRunner) wrapper(l k6Load, summary string) (string, error) {
	if len(l.Flows) > 1 || l.Arrivals {
		return c.mixedWrapper(l, summary)
	}
	scenario, vus := l.Flows[0], l.VUs[0]
	name := fmt.Sprintf("_lab_%s_%d.js", scenario, vus)
	js := fmt.Sprintf(`// Gerado pelo lab-carga: o cenário define o fluxo; a carga vem do painel.
import * as cenario from './%[1]s.js';
export * from './%[1]s.js';
export { default } from './%[1]s.js';

const base = Object.assign({}, cenario.options || {});
%[2]s
`, scenario, loadKeys) + fmt.Sprintf(wrapperTail, "{ carga: "+executor(vus, l.Duration, l.Ramp, l.Spike, "")+" }", summary, "{}")
	return name, os.WriteFile(filepath.Join(c.scenDir, name), []byte(js), 0o644)
}

// mixedWrapper runs several scenarios at the same time (misto and chegadas profiles):
// each module is imported under an alias and becomes a k6 scenario (in the sobrecarga
// situation, one per phase), named after it, with its own executor and load.
// setup/teardown of every module run, each with its own data.
func (c *runRunner) mixedWrapper(l k6Load, summary string) (string, error) {
	var imports, options, setups, teardowns, execs, scenarios strings.Builder
	total, keys := 0, map[string]bool{}
	for i, flow := range l.Flows {
		total += l.VUs[i]
		alias := fmt.Sprintf("f%d", i)
		fn := fmt.Sprintf("lab_%d_%s", i, nonIdentifier.ReplaceAllString(flow, "_"))
		path, _ := json.Marshal("./" + flow + ".js")
		// The k6 scenario name becomes the "scenario" tag of each request.
		name := nonScenarioName.ReplaceAllString(flow, "_")
		if keys[name] {
			name = fmt.Sprintf("%s-%d", name, i)
		}
		keys[name] = true
		fmt.Fprintf(&imports, "import * as %s from %s;\n", alias, path)
		fmt.Fprintf(&options, "%s.options || {}, ", alias)
		fmt.Fprintf(&setups, "%[1]s.setup ? %[1]s.setup() : undefined, ", alias)
		// Setup data crosses k6 as JSON (undefined turns into null): flows without setup get undefined, as when run alone.
		fmt.Fprintf(&teardowns, "    if (%[1]s.teardown) %[1]s.teardown(%[1]s.setup ? data[%[2]d] : undefined);\n", alias, i)
		fmt.Fprintf(&execs, "export function %[1]s(data) { return %[2]s.default(%[2]s.setup ? data[%[3]d] : undefined); }\n", fn, alias, i)
		if l.Arrivals {
			for _, sc := range arrivalScenarios(name, fn, l.VUs[i], parseSeconds(l.Duration), l.Ramp, l.Situation) {
				fmt.Fprintf(&scenarios, "\n        %s,", sc)
			}
			continue
		}
		key, _ := json.Marshal(name)
		fmt.Fprintf(&scenarios, "\n        %s: %s,", key, executor(l.VUs[i], l.Duration, l.Ramp, l.Spike, fn))
	}
	file, thresholds := fmt.Sprintf("_lab_%s_%d.js", MixedScenario, total), "{}"
	if l.Arrivals {
		file, thresholds = fmt.Sprintf("_lab_%s_%d.js", ArrivalsScenario, total), phaseThresholds(l.Situation)
	}
	js := fmt.Sprintf(`// Gerado pelo lab-carga: todos os fluxos ao mesmo tempo; a carga vem do painel.
%[1]s
const base = Object.assign({}, %[2]s);
%[3]s

export function setup() { return [%[4]s]; }
export function teardown(data) {
%[5]s}
%[6]s
`, imports.String(), strings.TrimSuffix(options.String(), ", "), loadKeys, strings.TrimSuffix(setups.String(), ", "),
		teardowns.String(), execs.String()) + fmt.Sprintf(wrapperTail, "{"+scenarios.String()+"\n    }", summary, thresholds)
	return file, os.WriteFile(filepath.Join(c.scenDir, file), []byte(js), 0o644)
}

// restoreState brings the database and, when the lab manages them, the stored files back
// to the state right after seeding. A failure in either aborts the round: a level on a
// half-restored state would report misleading errors (e.g. 404 on documents).
func (c *runRunner) restoreState(ctx context.Context) error {
	if c.filesSnapshot {
		c.stepMsg("Restaurando o banco e os arquivos")
	} else {
		c.stepMsg("Restaurando o banco")
	}
	// Workers stopped while swapping DB (otherwise they lose connection and fail) and
	// files, so none of them writes during the restore.
	bg := c.backgroundServices()
	if len(bg) > 0 {
		c.runCmd(ctx, "docker", c.compose(append([]string{"stop", "-t", "70"}, bg...)...)...)
	}
	if err := c.restoreDB(ctx); err != nil {
		return fmt.Errorf("falha ao restaurar o banco: %w", err)
	}
	if c.filesSnapshot {
		if err := c.restoreFiles(ctx); err != nil {
			fmt.Fprintf(c.log, "aviso: não foi possível restaurar os arquivos de %s: %v\n", storageDir, err)
			return fmt.Errorf("falha ao restaurar os arquivos da aplicação: %w", err)
		}
	}
	if len(bg) > 0 {
		c.runCmd(ctx, "docker", c.compose(append([]string{"start"}, bg...)...)...)
	}
	return nil
}

// runRound runs a scenario at a user level, measuring containers, PHP-FPM and database.
func (c *runRunner) runRound(ctx context.Context, scenario string, vus int) error {
	base := c.p.RoundBase(scenario, vus)
	if c.p.RestoreDB {
		if err := c.restoreState(ctx); err != nil {
			return err
		}
	}
	if err := c.warmUpLevel(ctx, scenario, vus, base); err != nil {
		return err
	}
	c.startCollection(base)
	c.enableQueryLog(ctx)
	c.startAppRoutes(ctx)
	c.collectSMTP(ctx, base+"-smtp-inicio.json")

	sctx, stopSample := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		c.sample(sctx, base)
		close(done)
	}()
	load := c.roundLoad(scenario, vus)
	c.stepMsg("%s", load.description())
	err := c.runK6(ctx, load, base)
	stopSample()
	<-done
	// Preserve the measured window even if k6 was killed, failed to start or left
	// no result file. Cancellation must not cancel the evidence collection.
	evidenceCtx, stopEvidence := context.WithTimeout(context.Background(), time.Minute)
	c.saveRoundLog(evidenceCtx, base)
	_, dbLog, _, _ := roundDiagnosticsFiles(c.outDir, base)
	c.collectDBLog(evidenceCtx, dbLog)
	stopEvidence()
	if err != nil {
		fmt.Fprintf(c.log, "aviso: k6 terminou com falha; confira as evidências em %s-app.log e %s-coleta.json\n", base, base)
		if php := readPHPLog(filepath.Join(c.outDir, base+"-app.log")); php != nil {
			for _, fatal := range php.Fatal {
				fmt.Fprintf(c.log, "aviso: PHP na rodada: %s (%d ocorrência(s))\n", fatal.Name, fatal.N)
			}
			for _, killed := range php.Killed {
				fmt.Fprintf(c.log, "aviso: PHP na rodada: %s (%d ocorrência(s))\n", killed.Name, killed.N)
			}
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		var killed *k6KilledError
		if errors.As(err, &killed) {
			// Partial points of a killed generator are not a measurement: stop here.
			return fmt.Errorf("a rodada %s com %d usuário(s) foi interrompida: %w", scenario, vus, err)
		}
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			return fmt.Errorf("k6: %w", err)
		}
		fmt.Fprintf(c.log, "aviso: k6 terminou com código %d\n", exitErr.ExitCode())
	}
	if _, err := os.Stat(filepath.Join(c.outDir, base+".json.gz")); err != nil {
		if c.lastK6Error != "" {
			return fmt.Errorf("o cenário %s falhou no k6: %s", scenario, c.lastK6Error)
		}
		return fmt.Errorf("o k6 não gerou resultados para %s (veja o log)", scenario)
	}
	c.collectSMTP(ctx, base+"-smtp-fim.json")
	c.collectAppRoutes(ctx, filepath.Join(c.outDir, base+"-rotas-app.json"))
	queries := c.collectQueries(ctx, filepath.Join(c.outDir, base+"-queries.tsv"))
	c.explainQueries(ctx, queries, filepath.Join(c.outDir, base+"-planos.json"))
	c.collectQueues(ctx, filepath.Join(c.outDir, base+"-filas.tsv"))
	if id := c.containerID(ctx, c.svc("app")); id != "" {
		out, _ := exec.CommandContext(ctx, "docker", "inspect", "-f",
			"oom_killed={{.State.OOMKilled}} restarts={{.RestartCount}} status={{.State.Status}}", id).Output()
		os.WriteFile(filepath.Join(c.outDir, base+"-container.txt"), out, 0o644)
	}
	return nil
}

// runK6 runs the scenario in a container pinned to the generator cores, on the environment network.
// With empty base it is warmup: nothing is recorded.
func (c *runRunner) runK6(ctx context.Context, load k6Load, base string) error {
	summary := base + "-resumo.json"
	if base == "" {
		summary = "aquecimento-resumo.json"
	}
	script, err := c.wrapper(load, summary)
	if err != nil {
		return err
	}
	name := "lab-k6-" + c.e.ID
	args := []string{"run", "--name", name,
		"--network", c.k6Network(),
		"-p", fmt.Sprintf("127.0.0.1:%d:6565", c.lab.Config.K6APIPort),
		"--cpuset-cpus", c.lab.Config.GeneratorCPUs,
		"--memory", c.lab.Config.K6Memory,
		"--memory-swap", c.lab.Config.K6Memory,
		"--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()),
		"-v", c.scenDir + ":/cenarios:ro",
		"-v", c.outDir + ":/resultados",
		"-w", "/cenarios",
	}
	for k, v := range c.p.Variables {
		args = append(args, "-e", k+"="+v)
	}
	args = append(args, "-e", "BASE_URL="+c.baseURL)
	outputs := []string{}
	if base != "" {
		if c.lab.Config.K6HTML {
			args = append(args, "-e", "K6_WEB_DASHBOARD=true", "-e", "K6_WEB_DASHBOARD_PORT=-1",
				"-e", "K6_WEB_DASHBOARD_EXPORT=/resultados/"+base+".html")
		} else {
			args = append(args, "-e", "K6_WEB_DASHBOARD=false")
		}
		outputs = append(outputs, "--out", "json=/resultados/"+base+".json.gz")
	}
	args = append(args, c.lab.Config.K6Image, "run", "--address", "0.0.0.0:6565", "--quiet", "--insecure-skip-tls-verify")
	args = append(append(args, outputs...), "/cenarios/"+script)

	var stderrBuf bytes.Buffer
	cmd := c.command(ctx, "docker", args...)
	cmd.Stdout, cmd.Stderr = c.log, io.MultiWriter(c.log, &stderrBuf)
	err = cmd.Run()
	// Without --rm: preserves the real cause before removing only this generator.
	diagCtx, cancelDiag := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelDiag()
	state, inspectErr := exec.CommandContext(diagCtx, "docker", "inspect", "--format",
		`{"estado":{{json .State}},"memoria_limite":{{.HostConfig.Memory}}}`, name).Output()
	var killed *k6KilledError
	if inspectErr == nil {
		os.WriteFile(filepath.Join(c.outDir, strings.TrimSuffix(summary, "-resumo.json")+"-k6-container.json"), state, 0o644)
		if err != nil && ctx.Err() == nil {
			killed = k6Killed(state)
		}
	}
	exec.CommandContext(diagCtx, "docker", "rm", "-f", name).Run()
	if base != "" {
		if c.e.Limits == nil {
			c.e.Limits = map[string][2]float64{}
		}
		c.e.Limits["k6"] = [2]float64{float64(CountCPUs(c.lab.Config.GeneratorCPUs)) * 100, resourceBytes(c.lab.Config.K6Memory)}
		saida := map[string]any{"sucesso": err == nil, "erro": fmt.Sprint(err)}
		if killed != nil {
			saida["causa"] = killed.Cause
		}
		b, _ := json.Marshal(saida)
		os.WriteFile(filepath.Join(c.outDir, base+"-k6-saida.json"), b, 0o644)
	}
	if err != nil && ctx.Err() == nil {
		if msg := k6Error(stderrBuf.String()); msg != "" {
			c.lastK6Error = msg
		}
	}
	if ctx.Err() != nil {
		// Killing the docker client does not stop the container.
		exec.Command("docker", "rm", "-f", name).Run()
	}
	if killed != nil {
		fmt.Fprintf(c.log, "erro: %s\n", killed.Cause)
		return killed
	}
	return err
}

// k6KilledError: the generator container was killed from outside (out of memory or a
// signal), so its partial points are not a measurement of the application.
type k6KilledError struct {
	Cause string // short, kept in -k6-saida.json and shown in the report
	OOM   bool
}

func (e *k6KilledError) Error() string {
	if !e.OOM {
		return e.Cause
	}
	return e.Cause + ". O limite é do gerador de carga, não da aplicação: cada usuário virtual guarda a própria cópia " +
		"dos dados devolvidos pelo setup() e dos arquivos lidos com open(), e no perfil misto cada fluxo roda o próprio setup(). " +
		"Devolva menos dados no setup() (massas grandes em SharedArray), use menos fluxos ou aumente k6_memoria no lab.json"
}

// k6Killed reads the generator state recorded by docker inspect; nil when k6 exited on its own.
func k6Killed(state []byte) *k6KilledError {
	var info struct {
		State struct {
			OOMKilled             bool
			ExitCode              int
			StartedAt, FinishedAt time.Time
		} `json:"estado"`
		MemoryLimit float64 `json:"memoria_limite"`
	}
	if json.Unmarshal(state, &info) != nil {
		return nil
	}
	s, elapsed := info.State, ""
	if !s.StartedAt.IsZero() && s.FinishedAt.After(s.StartedAt) {
		elapsed = " após " + strings.Replace(s.FinishedAt.Sub(s.StartedAt).Round(100*time.Millisecond).String(), ".", ",", 1)
	}
	switch {
	case s.OOMKilled:
		return &k6KilledError{OOM: true, Cause: fmt.Sprintf("o k6 ficou sem memória: atingiu o limite de %s do gerador%s e foi encerrado pelo Docker (código %d)",
			fmtBytes(info.MemoryLimit), elapsed, s.ExitCode)}
	case s.ExitCode > 128:
		return &k6KilledError{Cause: fmt.Sprintf("o k6 foi encerrado de fora pelo sinal %d (código %d)%s, sem falta de memória registrada", s.ExitCode-128, s.ExitCode, elapsed)}
	}
	return nil
}

// saveAppLogs saves the application and background logs (500 errors show up here). It
// reads the whole log and filters the access lines of successful requests: a "--tail"
// would keep only the last seconds of access lines and lose the exception.
func (c *runRunner) saveAppLogs() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := c.command(ctx, "docker", c.compose(append([]string{"logs", "--no-color", c.svc("app")}, c.backgroundServices()...)...)...)
	cmd.Stdout = nil // the pipe below replaces the run log
	pipe, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return
	}
	out, _ := filterAppLog(pipe)
	cmd.Wait()
	if strings.TrimSpace(out) != "" {
		os.WriteFile(filepath.Join(c.outDir, "app.log"), []byte(out), 0o644)
	}
}

// teardown removes containers, network and volumes. -t caps stop_grace_period from
// the project compose: at the end of the test there are no jobs to preserve.
func (c *runRunner) teardown() {
	c.stepMsg("Derrubando o ambiente")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	if err := c.runCmd(ctx, "docker", c.compose("--profile", "seed", "down", "-v", "--remove-orphans", "-t", "15")...); err != nil {
		fmt.Fprintf(c.log, "aviso: falha ao derrubar o ambiente: %v\n", err)
	}
}

// collectSMTP saves counters only from the lab's disposable SMTP receiver.
func (c *runRunner) collectSMTP(ctx context.Context, file string) {
	if c.p.Variables["MAIL_HOST"] != "smtp-lab" {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "docker", c.compose("exec", "-T", "smtp-lab", "python", "-c", "import urllib.request; print(urllib.request.urlopen('http://127.0.0.1:8025/metricas', timeout=2).read().decode())")...).Output()
	if err != nil {
		fmt.Fprintf(c.log, "aviso: contadores SMTP indisponíveis: %v\n", err)
		return
	}
	os.WriteFile(filepath.Join(c.outDir, file), out, 0o644)
}

// warmUpLevel runs after DB restoration and before measured collection. A
// dedicated read flow warms up admin profiles without creating new registrations.
func (c *runRunner) warmUpLevel(ctx context.Context, scenario string, vus int, base string) error {
	if c.p.Warmup != "quente" {
		return nil
	}
	flow := c.p.WarmupScenario
	if flow == "" {
		flow = scenario
		if p := c.p.LoadProfile(); p == ProfileMixed || p == ProfileArrivals {
			flow = c.p.Scenarios[0] // the mix itself needs at least one user per flow
		}
	}
	c.stepMsg("Aquecimento do nível: %s com %d usuário(s) por 15s; fora da medição", flow, min(2, vus))
	if err := c.runK6(ctx, warmupLoad(flow, vus), base+"-aquecimento"); err != nil {
		return fmt.Errorf("aquecimento do nível falhou: %w", err)
	}
	b, err := os.ReadFile(filepath.Join(c.outDir, base+"-aquecimento-resumo.json"))
	if err != nil {
		return fmt.Errorf("aquecimento sem resumo final: %w", err)
	}
	var summary struct {
		Requests  int      `json:"requisicoes"`
		ErrorsPct float64  `json:"erros_pct"`
		ChecksPct *float64 `json:"checks_pct"`
	}
	if json.Unmarshal(b, &summary) != nil || summary.Requests < 1 || summary.ErrorsPct > 0 || (summary.ChecksPct != nil && *summary.ChecksPct < 100) {
		return fmt.Errorf("aquecimento incompleto ou com checks reprovados: %s-aquecimento-resumo.json", base)
	}
	return nil
}
