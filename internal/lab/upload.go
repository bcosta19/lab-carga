package lab

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/bcosta19/lab-carga"
)

// Upload is a received .zip, already extracted and analyzed. It can be tested multiple times.
type Upload struct {
	ID        string    `json:"id"`
	Project   string    `json:"projeto"`
	Requester string    `json:"solicitante"`
	UserID    int64     `json:"usuario_id,omitempty"`
	DB        string    `json:"banco"` // mysql or pgsql
	File      string    `json:"arquivo"`
	Size      int64     `json:"tamanho"`
	Hash      string    `json:"hash"`
	CreatedAt time.Time `json:"criado_em"`
	Detection Detection `json:"deteccao"`
	// Upload generated from a repository (repository.go): project, commit and message.
	Repository string `json:"repositorio,omitempty"`
	Commit     string `json:"commit,omitempty"`
	Branch     string `json:"branch,omitempty"`
	Message    string `json:"mensagem,omitempty"`
}

// Detection is what the lab discovered by inspecting the uploaded code.
type Detection struct {
	Laravel        string   `json:"laravel"`
	PHPRequirement string   `json:"php_requisito"`
	SuggestedPHP   string   `json:"php_sugerido"`
	Frontend       bool     `json:"frontend"`
	Dockerfile     bool     `json:"dockerfile"`
	Apache         bool     `json:"apache,omitempty"` // Dockerfile on php:*-apache (mod_php, mpm_prefork)
	DockerPort     int      `json:"porta_docker"`
	Seeders        []string `json:"seeders"`
	Scenarios      []string `json:"cenarios"`
	ExampleDB      string   `json:"banco_exemplo"`
	Redis          bool     `json:"redis"`
	Warnings       []string `json:"avisos"`
	// Variables read by seeders (env('X')) and scenarios (__ENV.X).
	Variables []ProjectVar `json:"variaveis"`
	// Workers (queue:work) and scheduler (schedule:work) declared in the project compose.
	Workers   []WorkerQueue `json:"workers"`
	Scheduler bool          `json:"agendador"`
	// Project compose, as the lab understood it (nil: no compose).
	Compose *ComposeInfo `json:"compose,omitempty"`
	// lab-carga/montagem.json: the parts pinned by the developer in the repository.
	Setup json.RawMessage `json:"montagem,omitempty"`
	// "variantes" of montagem.json: named sets of parts the project describes (e.g. how it
	// believes homologation runs), picked as a whole for a test.
	Variants []Variant `json:"variantes,omitempty"`
}

type ProjectVar struct {
	Name       string `json:"nome"`
	Default    string `json:"padrao"`
	HasDefault bool   `json:"tem_padrao"`
	Source     string `json:"onde"`
}

var PHPVersions = []string{"8.1", "8.2", "8.3", "8.4", "8.5"}

func (l *Lab) UploadDir(id string) string { return filepath.Join(l.dataDir, "envios", id) }

// Directories and files excluded from the environment: recreated during build or
// potentially containing configuration/secrets from the developer's machine.
func ignoreInZip(rel string) bool {
	// Installable dependencies live at the root. resources/views/vendor and
	// public/vendor are application code/resources and must be included.
	if rel == "vendor" || strings.HasPrefix(rel, "vendor/") || rel == "node_modules" || strings.HasPrefix(rel, "node_modules/") {
		return true
	}
	parts := strings.Split(rel, "/")
	for _, p := range parts {
		switch p {
		case ".git", ".idea", ".vscode", "__MACOSX":
			return true
		}
	}
	base := parts[len(parts)-1]
	if base == ".env" || (strings.HasPrefix(base, ".env.") && base != ".env.example") || base == ".DS_Store" {
		return true
	}
	switch {
	case rel == "public/hot", rel == "public/storage",
		strings.HasPrefix(rel, "storage/logs/"),
		strings.HasPrefix(rel, "storage/framework/cache/"),
		strings.HasPrefix(rel, "storage/framework/sessions/"),
		strings.HasPrefix(rel, "storage/framework/views/"),
		strings.HasPrefix(rel, "bootstrap/cache/") && strings.HasSuffix(rel, ".php"):
		return true
	}
	return false
}

// slugify creates a short accent-free identifier for folder names.
func slugify(text string) string {
	noAccents := strings.NewReplacer("á", "a", "à", "a", "â", "a", "ã", "a", "é", "e", "ê", "e", "í", "i",
		"ó", "o", "ô", "o", "õ", "o", "ú", "u", "ü", "u", "ç", "c").Replace(strings.ToLower(text))
	slug := strings.Trim(regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(noAccents, "-"), "-")
	if len(slug) > 30 {
		slug = strings.Trim(slug[:30], "-")
	}
	if slug == "" {
		slug = "app"
	}
	return slug
}

// createUploadDir reserves dados/envios/<date>-<project> for a new upload.
func (l *Lab) createUploadDir(u *Upload) (string, error) {
	base := u.CreatedAt.Format("20060102-150405") + "-" + slugify(u.Project)
	u.ID = base
	for i := 2; ; i++ {
		if err := os.Mkdir(l.UploadDir(u.ID), 0o755); err == nil {
			return l.UploadDir(u.ID), nil
		} else if !os.IsExist(err) {
			return "", err
		}
		u.ID = fmt.Sprintf("%s-%d", base, i)
	}
}

// ReceiveUpload extracts the application .zip and, optionally, a scenarios file
// (.js or .zip), and analyzes the project.
// ReceiveUpload receives files already written to disk by the dashboard (scenFile may be empty).
func (l *Lab) ReceiveUpload(project, requester, db, zipName, receivedZipFile, scenName, scenFile string, userID int64) (*Upload, error) {
	u := &Upload{Project: project, Requester: requester, UserID: userID, DB: db, File: filepath.Base(zipName), CreatedAt: time.Now()}
	dir, err := l.createUploadDir(u)
	if err != nil {
		return nil, err
	}
	fail := func(err error) (*Upload, error) {
		os.RemoveAll(dir)
		return nil, err
	}

	zipFile := filepath.Join(dir, "app.zip")
	if err := os.Rename(receivedZipFile, zipFile); err != nil {
		return fail(err)
	}
	f, err := os.Open(zipFile)
	if err != nil {
		return fail(err)
	}
	h := sha256.New()
	n, err := io.Copy(h, f)
	f.Close()
	if err != nil {
		return fail(err)
	}
	u.Size, u.Hash = n, hex.EncodeToString(h.Sum(nil))[:12]

	codeDir := filepath.Join(dir, "codigo")
	if err := extractZip(zipFile, codeDir, true); err != nil {
		return fail(err)
	}
	os.Remove(zipFile)
	if _, err := os.Stat(filepath.Join(codeDir, "artisan")); err != nil {
		return fail(errors.New("o .zip não parece ser um projeto Laravel: não há o arquivo artisan na raiz (nem numa única pasta dentro do zip)"))
	}
	if err := l.finalizeUpload(u, dir, scenName, scenFile); err != nil {
		return fail(err)
	}
	return u, nil
}

// finalizeUpload gathers scenarios (lab-carga/ folder in the code + separately uploaded
// file), analyzes the project, validates the scenarios in k6 and persists the upload.
func (l *Lab) finalizeUpload(u *Upload, dir, scenName, scenFile string) error {
	codeDir := filepath.Join(dir, "codigo")
	fail := func(err error) error { return err }

	// Scenarios: lab-carga/ folder from the project + separately uploaded file.
	scenDir := filepath.Join(dir, "cenarios")
	os.MkdirAll(scenDir, 0o755)
	if _, err := os.Stat(filepath.Join(codeDir, "lab-carga")); err == nil {
		if err := copyDir(filepath.Join(codeDir, "lab-carga"), scenDir); err != nil {
			return fail(err)
		}
	}
	if scenFile != "" {
		switch strings.ToLower(filepath.Ext(scenName)) {
		case ".zip":
			if err := extractZip(scenFile, scenDir, false); err != nil {
				return fail(fmt.Errorf("cenários: %w", err))
			}
		case ".js":
			if err := os.Rename(scenFile, filepath.Join(scenDir, filepath.Base(scenName))); err != nil {
				return fail(err)
			}
		default:
			return fail(errors.New("os cenários devem ser um arquivo .js ou um .zip com arquivos .js"))
		}
	}
	// The lab library is made available as ./lab.js if the project didn't bring its own.
	if _, err := os.Stat(filepath.Join(scenDir, "lab.js")); err != nil {
		b, _ := labcarga.Runtime.ReadFile("runtime/k6/lab.js")
		os.WriteFile(filepath.Join(scenDir, "lab.js"), b, 0o644)
	}

	u.Detection = Detect(codeDir, scenDir)
	if len(u.Detection.Scenarios) == 0 {
		return fail(errors.New("nenhum cenário k6 encontrado: coloque os arquivos .js na pasta lab-carga/ do projeto ou envie-os no campo de cenários (cada cenário precisa de \"export default function\")"))
	}
	// Syntax error surfaces now, rather than after minutes of build.
	if !l.Demo {
		for _, c := range u.Detection.Scenarios {
			if err := l.validateScenario(scenDir, c); err != nil {
				return fail(err)
			}
		}
	}
	return l.SaveUpload(u)
}

// k6 evaluates top-level JavaScript during inspect, before a run is queued.
var scenarioInspectionSlots = make(chan struct{}, 2)

type inspectionOutput struct{ bytes.Buffer }

func (o *inspectionOutput) Write(p []byte) (int, error) {
	const limit = 32 << 10
	o.Buffer.Write(p[:min(len(p), limit-o.Len())])
	return len(p), nil
}

// inspectScenario loads and validates the script without running a scenario.
func (l *Lab) inspectScenario(scenDir, name string) error {
	if l.Demo {
		return errors.New("a validação k6 não é executada no modo demonstração")
	}
	select {
	case scenarioInspectionSlots <- struct{}{}:
		defer func() { <-scenarioInspectionSlots }()
	default:
		return errors.New("a validação de cenários está ocupada; tente novamente")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	container := "lab-k6-inspect-" + strings.ToLower(rand.Text())
	cmd := exec.CommandContext(ctx, "docker", "run", "--rm", "--name", container, "--network", "none",
		"--cpus", "1", "--memory", l.Config.K6Memory, "--memory-swap", l.Config.K6Memory, "--pids-limit", "128",
		"--log-driver", "none", "--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()),
		"-v", scenDir+":/cenarios:ro", "-w", "/cenarios", l.Config.K6Image, "inspect", "/cenarios/"+name+".js")
	var out inspectionOutput
	cmd.Stdout, cmd.Stderr, cmd.WaitDelay = &out, &out, 5*time.Second
	err := cmd.Run()
	if ctx.Err() != nil {
		cleanup, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		exec.CommandContext(cleanup, "docker", "rm", "-f", container).Run()
		return fmt.Errorf("a validação de %s.js excedeu um minuto", name)
	}
	if err == nil {
		return nil
	}
	if msg := k6Error(out.String()); msg != "" {
		return fmt.Errorf("o cenário %s.js tem erro: %s", name, strings.TrimPrefix(msg, name+".js: "))
	}
	return fmt.Errorf("não foi possível validar o cenário %s.js: %v", name, err)
}

var reK6Error = regexp.MustCompile(`level=error msg="(.*)"`)

// k6Error extracts the last error message from k6, without the loading prefix.
func k6Error(out string) string {
	m := reK6Error.FindAllStringSubmatch(out, -1)
	if m == nil {
		return ""
	}
	msg := m[len(m)-1][1]
	if i := strings.LastIndex(msg, "file:///cenarios/"); i >= 0 {
		msg = msg[i+len("file:///cenarios/"):]
	}
	return strings.ReplaceAll(msg, `\"`, `"`)
}

// extractZip extracts while protecting against paths outside the destination. If laravelRoot,
// strips a single top-level folder ("project-main/" zip) and ignores files that shouldn't enter the build.
func extractZip(file, dest string, laravelRoot bool) error {
	r, err := zip.OpenReader(file)
	if err != nil {
		return fmt.Errorf("arquivo .zip inválido: %w", err)
	}
	defer r.Close()

	prefix := ""
	if laravelRoot {
		prefix = singlePrefix(r.File)
	}
	const maxZipBytes = 3 << 30
	var total uint64
	for _, f := range r.File {
		name := strings.ReplaceAll(f.Name, "\\", "/")
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		rel := path.Clean(strings.TrimPrefix(name, prefix))
		if rel == "." || rel == "" {
			continue
		}
		if strings.HasPrefix(rel, "../") || rel == ".." || path.IsAbs(rel) {
			return fmt.Errorf("caminho inválido no zip: %s", f.Name)
		}
		if laravelRoot && ignoreInZip(rel) {
			continue
		}
		destFile := filepath.Join(dest, filepath.FromSlash(rel))
		if f.FileInfo().IsDir() {
			os.MkdirAll(destFile, 0o755)
			continue
		}
		if !f.Mode().IsRegular() {
			continue // symlinks and the like
		}
		if f.UncompressedSize64 > maxZipBytes-total {
			return errors.New("o conteúdo do zip passa de 3 GB")
		}
		total += f.UncompressedSize64
		if err := os.MkdirAll(filepath.Dir(destFile), 0o755); err != nil {
			return err
		}
		if err := extractFile(f, destFile); err != nil {
			return err
		}
	}
	return nil
}

func extractFile(f *zip.File, dest string) error {
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	mode := os.FileMode(0o644)
	if f.Mode()&0o111 != 0 {
		mode = 0o755
	}
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, rc)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return err
}

// singlePrefix returns "folder/" when artisan is not at the root of the zip, but in a single folder.
func singlePrefix(files []*zip.File) string {
	for _, f := range files {
		if f.Name == "artisan" {
			return ""
		}
	}
	for _, f := range files {
		name := strings.ReplaceAll(f.Name, "\\", "/")
		if strings.HasSuffix(name, "/artisan") && strings.Count(name, "/") == 1 && !strings.HasPrefix(name, "__MACOSX") {
			return strings.TrimSuffix(name, "artisan")
		}
	}
	return ""
}

func copyDir(src, dst string) error {
	return filepath.Walk(src, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, b, 0o644)
	})
}

var (
	// "export default function" or "export { x as default }"; not "export { default as x } from".
	reExportDefault = regexp.MustCompile(`export\s+default\b|export\s*\{[^}]*\bas\s+default\b|export\s*\{\s*default\s*\}`)
	reExpose        = regexp.MustCompile(`(?mi)^\s*EXPOSE\s+(\d+)`)
	reFromApache    = regexp.MustCompile(`(?mi)^\s*FROM\s+\S*php:\S*apache`)
	reVersion       = regexp.MustCompile(`(\d+)\.(\d+)`)
	reSeederClass   = regexp.MustCompile(`class\s+(\w+)\s+extends\s+\S*Seeder`)
)

func Detect(codeDir, scenDir string) Detection {
	d := Detection{}

	var composer struct {
		Require map[string]string `json:"require"`
	}
	if b, err := os.ReadFile(filepath.Join(codeDir, "composer.json")); err == nil {
		json.Unmarshal(b, &composer)
	}
	d.PHPRequirement = composer.Require["php"]
	d.SuggestedPHP = suggestPHP(d.PHPRequirement)
	d.Laravel = composer.Require["laravel/framework"]
	var lock struct {
		Packages []struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"packages"`
	}
	if b, err := os.ReadFile(filepath.Join(codeDir, "composer.lock")); err == nil {
		json.Unmarshal(b, &lock)
		for _, p := range lock.Packages {
			if p.Name == "laravel/framework" {
				d.Laravel = strings.TrimPrefix(p.Version, "v")
			}
			if p.Name == "predis/predis" {
				d.Redis = true
			}
		}
	} else {
		d.Warnings = append(d.Warnings, "Sem composer.lock: as dependências serão resolvidas na hora e podem sair diferentes das de produção.")
	}

	if b, err := os.ReadFile(filepath.Join(codeDir, "package.json")); err == nil && strings.Contains(string(b), `"build"`) {
		d.Frontend = true
	}
	if b, err := os.ReadFile(filepath.Join(codeDir, "Dockerfile")); err == nil {
		d.Dockerfile = true
		d.Apache = reFromApache.Match(b)
		if m := reExpose.FindStringSubmatch(string(b)); m != nil {
			d.DockerPort, _ = strconv.Atoi(m[1])
		}
	}

	d.Workers, d.Scheduler = composeWorkers(codeDir)
	d.Compose = analyzeCompose(codeDir)

	if b, err := os.ReadFile(filepath.Join(codeDir, "lab-carga", "montagem.json")); err == nil {
		var test Params
		if err := json.Unmarshal(b, &test); err != nil {
			d.Warnings = append(d.Warnings, "lab-carga/montagem.json inválido, ignorado: "+err.Error())
		} else {
			d.Setup = json.RawMessage(b)
			var warnings []string
			d.Variants, warnings = parseVariants(b)
			d.Warnings = append(d.Warnings, warnings...)
		}
	}
	d.homologAssumption()

	if env, order, err := readEnv(filepath.Join(codeDir, ".env.example")); err == nil {
		// Deploy template: ${VAR} values filled by CI. Without CI, they remain empty.
		var empty []string
		for _, k := range order {
			if strings.Contains(env[k], "${") && !isLabVar(k) && strings.TrimSpace(envsubst(env[k], withoutKey(env, k))) == "" {
				empty = append(empty, k)
			}
		}
		// Enabled captcha blocks automated login in scenarios: separate warning.
		for _, k := range order {
			if strings.Contains(k, "CAPTCHA") && (strings.HasSuffix(k, "_ENABLED") || strings.HasSuffix(k, "_ENABLE") || strings.HasSuffix(k, "_ATIVO")) {
				d.Warnings = append(d.Warnings, fmt.Sprintf("O projeto usa captcha (%s). Se ele estiver ligado no login ou nos formulários dos cenários, o teste vai falhar: informe %s=false em Variáveis de ambiente.", k, k))
			}
		}
		if len(empty) > 0 {
			d.Warnings = append(d.Warnings, fmt.Sprintf("O .env.example é um modelo de deploy (valores ${VAR} preenchidos pelo CI). "+
				"Estas variáveis ficarão com o padrão do config/: %s. Se alguma importar para o teste (ex.: desligar captcha no login), informe em Variáveis de ambiente.",
				strings.Join(empty, ", ")))
		}
		if v := env["DB_CONNECTION"]; !strings.Contains(v, "$") { // CI templates bring ${DB_CONNECTION}
			d.ExampleDB = v
		}
		for _, k := range []string{"CACHE_STORE", "CACHE_DRIVER", "SESSION_DRIVER", "QUEUE_CONNECTION"} {
			if env[k] == "redis" {
				d.Redis = true
			}
		}
	} else {
		d.Warnings = append(d.Warnings, "Sem .env.example: o ambiente usa só as variáveis do laboratório e as que você informar.")
	}

	seeders, _ := filepath.Glob(filepath.Join(codeDir, "database", "seeders", "*.php"))
	for _, s := range seeders {
		b, _ := os.ReadFile(s)
		if m := reSeederClass.FindSubmatch(b); m != nil {
			d.Seeders = append(d.Seeders, string(m[1]))
		}
	}
	sort.Slice(d.Seeders, func(i, j int) bool {
		// LabCargaSeeder first, then DatabaseSeeder, then the rest.
		weight := func(s string) int {
			switch s {
			case "LabCargaSeeder":
				return 0
			case "DatabaseSeeder":
				return 1
			}
			return 2
		}
		if weight(d.Seeders[i]) != weight(d.Seeders[j]) {
			return weight(d.Seeders[i]) < weight(d.Seeders[j])
		}
		return d.Seeders[i] < d.Seeders[j]
	})

	d.Variables = projectVariables(codeDir, scenDir)

	scripts, _ := filepath.Glob(filepath.Join(scenDir, "*.js"))
	for _, s := range scripts {
		b, _ := os.ReadFile(s)
		if reExportDefault.Match(b) && !strings.HasPrefix(filepath.Base(s), "_") {
			d.Scenarios = append(d.Scenarios, strings.TrimSuffix(filepath.Base(s), ".js"))
		}
	}
	sort.Strings(d.Scenarios)
	return d
}

// suggestPHP picks the PHP version based on composer.json requirement: the highest up to
// 8.4 (most common in production today) allowed by the requirement.
var (
	reEnvPHP = regexp.MustCompile(`env\(\s*['"]([A-Z][A-Z0-9_]*)['"]\s*(?:,\s*([^)]*?))?\s*\)`)
	reEnvK6  = regexp.MustCompile("__ENV\\.([A-Z][A-Z0-9_]*)(?:\\s*\\|\\|\\s*(['\"`])([^'\"`]*)['\"`])?")
)

// projectVariables finds variables read by seeders and scenarios,
// so the developer can see what can (or must) be set in the dashboard.
func projectVariables(codeDir, scenDir string) []ProjectVar {
	byName := map[string]*ProjectVar{}
	record := func(name, def string, hasDef bool, source string) {
		if isLabVar(name) || name == "BASE_URL" {
			return
		}
		v := byName[name]
		if v == nil {
			v = &ProjectVar{Name: name, Source: source}
			byName[name] = v
		} else if !strings.Contains(v.Source, source) {
			v.Source += ", " + source
		}
		if hasDef && !v.HasDefault {
			v.Default, v.HasDefault = strings.Trim(strings.TrimSpace(def), `'"`), true
		}
	}
	seeders, _ := filepath.Glob(filepath.Join(codeDir, "database", "seeders", "*.php"))
	for _, file := range seeders {
		b, _ := os.ReadFile(file)
		for _, m := range reEnvPHP.FindAllStringSubmatch(string(b), -1) {
			record(m[1], m[2], m[2] != "", "seeder "+strings.TrimSuffix(filepath.Base(file), ".php"))
		}
	}
	for _, pattern := range []string{"*.js", "*.mjs"} {
		scripts, _ := filepath.Glob(filepath.Join(scenDir, pattern))
		for _, file := range scripts {
			if filepath.Base(file) == "lab.js" || strings.HasPrefix(filepath.Base(file), "_lab_") {
				continue
			}
			b, _ := os.ReadFile(file)
			for _, m := range reEnvK6.FindAllStringSubmatch(string(b), -1) {
				record(m[1], m[3], m[2] != "", "cenários")
			}
		}
	}
	list := make([]ProjectVar, 0, len(byName))
	for _, v := range byName {
		list = append(list, *v)
	}
	// Without default first: those are the ones that likely need to be provided.
	sort.Slice(list, func(i, j int) bool {
		if list[i].HasDefault != list[j].HasDefault {
			return !list[i].HasDefault
		}
		return list[i].Name < list[j].Name
	})
	return list
}

var (
	reComposeService = regexp.MustCompile(`^  ([A-Za-z0-9_.-]+):\s*$`)
	reWorkerQueue    = regexp.MustCompile(`--queue[= ]([A-Za-z0-9_.:,-]+)`)
	reComposeCPUs    = regexp.MustCompile(`cpus:\s*["']?([0-9.]+)`)
	reComposeMem     = regexp.MustCompile(`(?:memory|mem_limit):\s*["']?([0-9]+)\s*([MmGg])`)
)

// composeWorkers reads the project compose services that run queue:work (queues
// and limits) and schedule:work. Line-based reading: sufficient for common deploy composes.
func composeWorkers(codeDir string) ([]WorkerQueue, bool) {
	var text string
	for _, name := range []string{"compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml"} {
		if b, err := os.ReadFile(filepath.Join(codeDir, name)); err == nil {
			text = string(b)
			break
		}
	}
	var workers []WorkerQueue
	scheduler := false
	inServices, block := false, []string{}
	flush := func() {
		body := strings.Join(block, "\n")
		block = nil
		switch {
		case strings.Contains(body, "queue:work") || strings.Contains(body, "queue:listen"):
			w := WorkerQueue{Queues: "default", CPU: "0.5", Mem: "512m"}
			if m := reWorkerQueue.FindStringSubmatch(body); m != nil {
				w.Queues = m[1]
			}
			if m := reComposeCPUs.FindStringSubmatch(body); m != nil {
				w.CPU = m[1]
			}
			if m := reComposeMem.FindStringSubmatch(body); m != nil {
				w.Mem = m[1] + strings.ToLower(m[2])
			}
			workers = append(workers, w)
		case strings.Contains(body, "schedule:work") || strings.Contains(body, "schedule:run"):
			scheduler = true
		}
	}
	for _, line := range strings.Split(text, "\n") {
		switch {
		case strings.HasPrefix(line, "services:"):
			inServices = true
		case inServices && line != "" && !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "#"):
			flush()
			inServices = false
		case inServices && reComposeService.MatchString(line):
			flush()
			block = []string{line}
		case inServices:
			block = append(block, line)
		}
	}
	flush()
	return workers, scheduler
}

// isLabVar: variables that the lab always defines (database, key, production mode, log, email).
func isLabVar(k string) bool {
	for _, p := range []string{"LAB_CARGA", "APP_ENV", "APP_DEBUG", "APP_KEY", "APP_URL", "DB_", "LOG_CHANNEL", "LOG_LEVEL", "MAIL_MAILER", "REDIS_"} {
		if strings.HasPrefix(k, p) {
			return true
		}
	}
	return false
}

func withoutKey(env map[string]string, key string) map[string]string {
	m := make(map[string]string, len(env))
	for k, v := range env {
		if k != key {
			m[k] = v
		}
	}
	return m
}

func suggestPHP(req string) string {
	m := reVersion.FindStringSubmatch(req)
	if m == nil {
		return "8.4"
	}
	minimum := m[1] + "." + m[2]
	// "~8.2.0" and "8.2.*" pin the minor version.
	if strings.HasPrefix(strings.TrimSpace(req), "~") && strings.Count(req, ".") >= 2 || strings.Contains(req, ".*") {
		return withinVersions(minimum)
	}
	if minimum > "8.4" {
		return withinVersions(minimum)
	}
	return "8.4"
}

func withinVersions(v string) string {
	for _, x := range PHPVersions {
		if x == v {
			return v
		}
	}
	if v < PHPVersions[0] {
		return PHPVersions[0]
	}
	return PHPVersions[len(PHPVersions)-1]
}

func (l *Lab) SaveUpload(u *Upload) error {
	b, err := json.MarshalIndent(u, "", "  ")
	if err != nil {
		return err
	}
	return l.DB.SaveUpload(b)
}

func (l *Lab) LoadUpload(id string) (*Upload, error) {
	if !validID.MatchString(id) && !(l.Demo && (id == "demo-upload" || id == "demo-upload-baseline")) {
		return nil, os.ErrNotExist
	}
	b, err := l.DB.LoadUpload(id)
	if err != nil {
		return nil, err
	}
	var u Upload
	return &u, json.Unmarshal(b, &u)
}
