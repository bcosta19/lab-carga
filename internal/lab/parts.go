package lab

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// Environment parts: like in a car, each part can be swapped without touching the others.
// The environment (how the application is assembled) defines the body; database, Redis, PHP,
// and web server are parts with their own version, configuration, and limits.
const (
	EnvDefault    = "padrao"     // lab nginx + PHP-FPM
	EnvDockerfile = "dockerfile" // project Dockerfile image, standalone
	EnvCompose    = "compose"    // services from the project's compose.yaml
)

type ImageOption struct {
	Engine string `json:"motor"`
	Image  string `json:"imagem"`
	Name   string `json:"nome"`
}

// The first entry for each engine is the default.
var DBImages = []ImageOption{
	{"mysql", "mysql:8.4", "MySQL 8.4 (LTS)"},
	{"mysql", "mysql:8.0", "MySQL 8.0"},
	{"mariadb", "mariadb:11.4", "MariaDB 11.4 (LTS)"},
	{"mariadb", "mariadb:11.8", "MariaDB 11.8 (LTS)"},
	{"mariadb", "mariadb:10.11", "MariaDB 10.11 (LTS)"},
	{"mariadb", "mariadb:10.6", "MariaDB 10.6 (LTS)"},
	{"pgsql", "postgres:17-alpine", "PostgreSQL 17"},
	{"pgsql", "postgres:18-alpine", "PostgreSQL 18"},
	{"pgsql", "postgres:16-alpine", "PostgreSQL 16"},
	{"pgsql", "postgres:15-alpine", "PostgreSQL 15"},
	{"pgsql", "postgres:14-alpine", "PostgreSQL 14"},
}

var RedisImages = []ImageOption{
	{"redis", "redis:7-alpine", "Redis 7"},
	{"redis", "redis:8-alpine", "Redis 8"},
	{"redis", "valkey/valkey:8-alpine", "Valkey 8"},
}

var EngineNames = map[string]string{"mysql": "MySQL", "mariadb": "MariaDB", "pgsql": "PostgreSQL"}

var (
	validImage = regexp.MustCompile(`^[a-z0-9][a-z0-9._/-]{0,127}(:[A-Za-z0-9._-]{1,64})?$`)
	// Database server setting: work_mem=8MB, innodb_flush_log_at_trx_commit=2.
	validSetting = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,63}=[A-Za-z0-9_.,:%/+-]{1,128}$`)
	// php.ini directive: memory_limit=512M, opcache.jit=tracing.
	validIni = regexp.MustCompile(`^[a-z][a-z0-9_.]{0,63}=[^\r\n\x00]{1,200}$`)
)

func DefaultImage(list []ImageOption, engine string) string {
	for _, o := range list {
		if o.Engine == engine {
			return o.Image
		}
	}
	return ""
}

func FindImage(list []ImageOption, image string) *ImageOption {
	for i := range list {
		if list[i].Image == image {
			return &list[i]
		}
	}
	return nil
}

// engineFromImage guesses the database engine from the image name (empty if unrecognized).
func engineFromImage(image string) string {
	name, _, _ := strings.Cut(image, ":")
	name = name[strings.LastIndex(name, "/")+1:]
	switch {
	case strings.Contains(name, "mariadb"):
		return "mariadb"
	case strings.Contains(name, "mysql") || strings.Contains(name, "percona"):
		return "mysql"
	case strings.Contains(name, "postgres") || strings.Contains(name, "postgis") || strings.Contains(name, "timescale") || strings.Contains(name, "pgvector"):
		return "pgsql"
	}
	return ""
}

// isRedis recognizes Redis and compatible engines (Valkey, KeyDB, Dragonfly) from the image name.
func isRedis(image string) bool {
	name, _, _ := strings.Cut(image, ":")
	name = name[strings.LastIndex(name, "/")+1:]
	for _, r := range []string{"redis", "valkey", "keydb", "dragonfly"} {
		if strings.Contains(name, r) {
			return true
		}
	}
	return false
}

// customImage reports whether the application runs in the project's own image (without the lab's nginx + PHP-FPM).
func (p Params) customImage() bool {
	return p.Environment == EnvDockerfile || p.Environment == EnvCompose
}

// isMySQL reports whether db is MySQL or MariaDB, which speak the same protocol and use the same metrics (slow log).
func isMySQL(db string) bool { return db == "mysql" || db == "mariadb" }

// DBName describes the database part for the report: "PostgreSQL 16 (postgres:16-alpine)".
func (p Params) DBName() string {
	if o := FindImage(DBImages, p.DBImage); o != nil {
		return o.Name
	}
	return EngineNames[p.DB] + " (" + p.DBImage + ")"
}

func (p Params) RedisName() string {
	if o := FindImage(RedisImages, p.RedisImage); o != nil {
		return o.Name
	}
	return p.RedisImage
}

// Normalize fills in missing parts: legacy runs (before parts existed)
// ran with MySQL 8.4 or PostgreSQL 17, Redis 7, and nginx with 1 CPU and 256 MB.
func (p *Params) Normalize(uploadDB string) {
	if p.Environment == "" {
		p.Environment = EnvDefault
		if p.UseDockerfile {
			p.Environment = EnvDockerfile
		}
	}
	p.UseDockerfile = false
	setDefault(&p.DB, uploadDB)
	setDefault(&p.DB, "mysql")
	setDefault(&p.DBImage, DefaultImage(DBImages, p.DB))
	setDefault(&p.RedisImage, RedisImages[0].Image)
	setDefault(&p.RedisCPU, "0.5")
	setDefault(&p.RedisMem, "256m")
	setDefault(&p.Base, "alpine") // before the base part existed, the default environment was Alpine
	setDefault(&p.WebCPU, "1")
	setDefault(&p.WebMem, "256m")
	if p.Variables == nil {
		p.Variables = map[string]string{}
	}
}

// applySetup overlays the settings pinned by the developer in lab-carga/montagem.json
// onto the parameters (same keys as execucao.json: {"banco_imagem": "postgres:16-alpine", "redis": true}).
func applySetup(p *Params, setup json.RawMessage) error {
	db, image := p.DB, p.DBImage
	if err := json.Unmarshal(setup, p); err != nil {
		return err
	}
	// Changed engine without specifying an image: use the new engine's default image.
	if p.DB != db && p.DBImage == image {
		p.DBImage = ""
	}
	return nil
}

func validateParts(u *Upload, p *Params) error {
	switch p.Environment {
	case EnvDefault:
	case EnvDockerfile:
		if !u.Detection.Dockerfile {
			return fmt.Errorf("o projeto não tem Dockerfile")
		}
	case EnvCompose:
		c := u.Detection.Compose
		if c == nil {
			return fmt.Errorf("o projeto não tem compose.yaml")
		}
		if c.Error != "" {
			return fmt.Errorf("o compose do projeto não pôde ser lido: %s", c.Error)
		}
		if c.Service(p.ComposeEntry) == nil {
			return fmt.Errorf("serviço de entrada %q não existe no %s", p.ComposeEntry, c.File)
		}
		if c.Service(p.ComposeArtisan) == nil {
			return fmt.Errorf("serviço do artisan %q não existe no %s", p.ComposeArtisan, c.File)
		}
		if p.ComposeArtisan == c.DB || p.ComposeArtisan == c.Redis || p.ComposeEntry == c.DB || p.ComposeEntry == c.Redis {
			return fmt.Errorf("o serviço de entrada e o do artisan não podem ser o banco nem o Redis")
		}
	default:
		return fmt.Errorf("ambiente inválido: %q", p.Environment)
	}
	if EngineNames[p.DB] == "" {
		return fmt.Errorf("banco inválido: %q", p.DB)
	}
	if p.Base != "debian" && p.Base != "alpine" {
		return fmt.Errorf("base da imagem inválida: %q (debian ou alpine)", p.Base)
	}
	for _, img := range []string{p.DBImage, p.RedisImage} {
		if !validImage.MatchString(img) {
			return fmt.Errorf("imagem inválida: %q (ex.: postgres:16-alpine)", img)
		}
	}
	if o := FindImage(DBImages, p.DBImage); o != nil && o.Engine != p.DB {
		return fmt.Errorf("a imagem %s é de %s, mas o banco escolhido é %s", p.DBImage, EngineNames[o.Engine], EngineNames[p.DB])
	}
	if m := engineFromImage(p.DBImage); m != "" && m != p.DB && !(isMySQL(m) && isMySQL(p.DB)) {
		return fmt.Errorf("a imagem %s parece ser de %s, mas o banco escolhido é %s", p.DBImage, EngineNames[m], EngineNames[p.DB])
	}
	if len(p.DBSettings) > 30 || len(p.PHPIni) > 30 {
		return fmt.Errorf("no máximo 30 ajustes de banco e 30 de php.ini")
	}
	for _, a := range p.DBSettings {
		if !validSetting.MatchString(a) {
			return fmt.Errorf("ajuste do banco inválido: %q (use chave=valor, ex.: work_mem=8MB)", a)
		}
	}
	for _, a := range p.PHPIni {
		if !validIni.MatchString(a) {
			return fmt.Errorf("diretiva do php.ini inválida: %q (use chave=valor, ex.: memory_limit=512M)", a)
		}
	}
	return nil
}

// service is a compose service definition written as JSON (which is also valid YAML).
type service = map[string]any

// applyLimits applies CPU, memory, and tested environment CPU cores to a service.
func applyLimits(s service, cpu, mem, cpuset string) {
	if cpu != "" {
		s["cpus"] = parseCPU(cpu)
	}
	if mem != "" {
		s["mem_limit"] = mem
	}
	s["cpuset"] = cpuset
	delete(s, "deploy") // deploy.resources would conflict with cpus/mem_limit
}

// dbService builds the database part: selected image, lab credentials
// (app/app, root/root), buffer memory sized from container memory, and developer settings.
func (p Params) dbService() service {
	mem := resourceBytes(p.DBMem)
	s := service{"image": p.DBImage}
	if isMySQL(p.DB) {
		s["environment"] = map[string]string{"MYSQL_DATABASE": "app", "MYSQL_USER": "app", "MYSQL_PASSWORD": "app", "MYSQL_ROOT_PASSWORD": "root"}
		cmd := []string{fmt.Sprintf("--innodb-buffer-pool-size=%dM", int(mem*0.6)>>20), "--max-connections=500"}
		for _, a := range p.DBSettings {
			cmd = append(cmd, "--"+a)
		}
		s["command"] = cmd
		test := []string{"CMD", "mysqladmin", "ping", "-h", "127.0.0.1", "-uroot", "-proot", "--silent"}
		if p.DB == "mariadb" {
			// MariaDB 11 images no longer include mysql* binary names.
			test = []string{"CMD", "healthcheck.sh", "--connect", "--innodb_initialized"}
		}
		s["healthcheck"] = map[string]any{"test": test, "interval": "3s", "timeout": "3s", "retries": 100}
	} else {
		s["environment"] = map[string]string{"POSTGRES_DB": "app", "POSTGRES_USER": "app", "POSTGRES_PASSWORD": "app"}
		cmd := []string{"postgres", "-c", "shared_preload_libraries=pg_stat_statements", "-c", "pg_stat_statements.track=all",
			"-c", "max_connections=500", "-c", fmt.Sprintf("shared_buffers=%dMB", int(mem*0.25)>>20)}
		if p.NoJIT {
			cmd = append(cmd, "-c", "jit=off")
		}
		// Appended last: PostgreSQL keeps the last value for each parameter.
		for _, a := range p.DBSettings {
			cmd = append(cmd, "-c", a)
		}
		s["command"] = cmd
		s["healthcheck"] = map[string]any{"test": []string{"CMD-SHELL", "pg_isready -U app -d app"}, "interval": "3s", "timeout": "3s", "retries": 100}
	}
	return s
}

func (p Params) redisService() service {
	return service{
		"image":       p.RedisImage,
		"healthcheck": map[string]any{"test": []string{"CMD-SHELL", "redis-cli ping || valkey-cli ping"}, "interval": "3s", "retries": 30},
	}
}

// partsIni returns the file mounted in conf.d: the lab's diagnostic directives and the
// extra php.ini directives chosen in the panel (last, so they can override the lab's).
func (p Params) partsIni() string {
	var b strings.Builder
	// Fatal errors (memory exhausted, time limit) reach the container log, where the report
	// looks for them, also in project images that leave log_errors off.
	if len(p.PHPIni) > 0 {
		b.WriteString("; Ajustes do php.ini escolhidos no painel.\n")
	}
	for _, a := range p.PHPIni {
		k, v, _ := strings.Cut(a, "=")
		b.WriteString(k + " = " + v + "\n")
	}
	// Mandatory diagnostics win over optional tuning.
	b.WriteString("; Diagnóstico obrigatório do laboratório.\nlog_errors = On\nerror_log = /dev/stderr\n")
	return b.String()
}

// apacheConf limits Apache processes (mod_php with mpm_prefork, as in
// php:*-apache images): without a limit, it spawns up to 150 PHP processes and runs out of
// memory before saturating CPU. Empty when nothing needs to be changed in the image.
func (p Params) apacheConf() string {
	if p.FPMProcesses <= 0 && !p.NoKeepAlive {
		return ""
	}
	var b strings.Builder
	b.WriteString("# Gerado pelo lab-carga: processos do Apache escolhidos no painel.\n")
	if n := p.FPMProcesses; n > 0 {
		fmt.Fprintf(&b, "<IfModule mpm_prefork_module>\n    StartServers %d\n    MinSpareServers 1\n    MaxSpareServers %d\n"+
			"    ServerLimit %d\n    MaxRequestWorkers %d\n    MaxConnectionsPerChild 0\n</IfModule>\n", min(2, n), max(2, n/2), n, n)
	}
	if p.NoKeepAlive {
		b.WriteString("KeepAlive Off\n")
	}
	return b.String()
}

// PartDifferences lists the parts that changed between two runs so the comparison
// can warn that differences may come from the environment rather than the code.
func PartDifferences(a, b Params) []string {
	var d []string
	diff := func(name, va, vb string) {
		if va != vb {
			d = append(d, fmt.Sprintf("%s: %s → %s", name, emptyDash(va), emptyDash(vb)))
		}
	}
	envName := map[string]string{EnvDefault: "padrão", EnvDockerfile: "Dockerfile do projeto", EnvCompose: "compose do projeto"}
	diff("variante do projeto", a.Variant, b.Variant)
	diff("ambiente", envName[a.Environment], envName[b.Environment])
	diff("banco", a.DBName(), b.DBName())
	diff("ajustes do banco", strings.Join(a.DBSettings, " "), strings.Join(b.DBSettings, " "))
	diff("JIT do PostgreSQL", yesNo(!a.NoJIT), yesNo(!b.NoJIT))
	diff("recursos do banco", a.DBCPU+" CPU / "+a.DBMem, b.DBCPU+" CPU / "+b.DBMem)
	diff("PHP", a.PHP, b.PHP)
	diff("base da imagem PHP", a.Base, b.Base)
	diff("recursos do PHP", a.AppCPU+" CPU / "+a.AppMem, b.AppCPU+" CPU / "+b.AppMem)
	diff("processos PHP", fmt.Sprint(a.FPMProcesses), fmt.Sprint(b.FPMProcesses))
	diff("KeepAlive do Apache", yesNo(!a.NoKeepAlive), yesNo(!b.NoKeepAlive))
	diff("php.ini", strings.Join(a.PHPIni, " "), strings.Join(b.PHPIni, " "))
	diff("servidor web", a.WebCPU+" CPU / "+a.WebMem, b.WebCPU+" CPU / "+b.WebMem)
	redis := func(p Params) string {
		if !p.Redis {
			return "desligado"
		}
		return p.RedisName() + " " + p.RedisCPU + " CPU / " + p.RedisMem
	}
	diff("Redis", redis(a), redis(b))
	diff("workers da fila", yesNo(a.Worker), yesNo(b.Worker))
	diff("duração", a.Duration, b.Duration)
	diff("entrada gradual", fmt.Sprintf("%d s", a.Ramp), fmt.Sprintf("%d s", b.Ramp))
	diff("seeder", a.Seeder, b.Seeder)
	return d
}

func yesNo(b bool) string {
	if b {
		return "sim"
	}
	return "não"
}

func emptyDash(s string) string {
	if s == "" {
		return "–"
	}
	return s
}
