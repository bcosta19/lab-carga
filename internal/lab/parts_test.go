package lab

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Legacy runs from before parts existed ran with MySQL 8.4/PostgreSQL 17, Redis 7, and nginx 1 CPU/256 MB.
func TestNormalizeLegacyRun(t *testing.T) {
	p := Params{UseDockerfile: true}
	p.Normalize("pgsql")
	if p.Environment != EnvDockerfile || p.UseDockerfile {
		t.Errorf("ambiente = %q, usar_dockerfile = %v", p.Environment, p.UseDockerfile)
	}
	if p.DB != "pgsql" || p.DBImage != "postgres:17-alpine" || p.DBName() != "PostgreSQL 17" {
		t.Errorf("banco = %q %q", p.DB, p.DBImage)
	}
	if p.RedisImage != "redis:7-alpine" || p.WebCPU != "1" || p.WebMem != "256m" || p.Base != "alpine" {
		t.Errorf("peças padrão: %+v", p)
	}
	q := Params{}
	q.Normalize("mysql")
	if q.Environment != EnvDefault || q.DBImage != "mysql:8.4" {
		t.Errorf("padrão: %q %q", q.Environment, q.DBImage)
	}
}

func testUpload() *Upload {
	return &Upload{DB: "pgsql", Detection: Detection{Scenarios: []string{"fila"}, SuggestedPHP: "8.4", Seeders: []string{"LabCargaSeeder"}}}
}

func TestValidateParts(t *testing.T) {
	u := testUpload()
	if p := DefaultParams(u); p.Base != "debian" {
		t.Errorf("testes novos deveriam usar Debian (glibc), veio %q", p.Base)
	}
	cases := map[string]func(p *Params){
		"imagem de outro motor":    func(p *Params) { p.DBImage = "mysql:8.4" },
		"imagem parece outro":      func(p *Params) { p.DBImage = "bitnami/mysql:8" },
		"ajuste sem igual":         func(p *Params) { p.DBSettings = []string{"work_mem 8MB"} },
		"ajuste com injeção":       func(p *Params) { p.DBSettings = []string{"work_mem=8MB; rm -rf /"} },
		"php.ini com quebra":       func(p *Params) { p.PHPIni = []string{"memory_limit=1G\nx=1"} },
		"imagem inválida":          func(p *Params) { p.RedisImage = "Redis Latest" },
		"compose sem compose.yaml": func(p *Params) { p.Environment = EnvCompose },
		"dockerfile sem arquivo":   func(p *Params) { p.Environment = EnvDockerfile },
		"base desconhecida":        func(p *Params) { p.Base = "ubuntu" },
	}
	for name, modify := range cases {
		p := DefaultParams(u)
		modify(&p)
		if err := validate(u, &p); err == nil {
			t.Errorf("%s: deveria falhar", name)
		}
	}
	p := DefaultParams(u)
	p.DBImage, p.DBSettings, p.PHPIni = "postgis/postgis:17-3.5", []string{"work_mem=8MB", "random_page_cost=1.1"}, []string{"memory_limit=512M"}
	if err := validate(u, &p); err != nil {
		t.Errorf("peças válidas recusadas: %v", err)
	}
}

func TestDBService(t *testing.T) {
	p := Params{DB: "pgsql", DBImage: "postgres:16-alpine", DBMem: "1g", NoJIT: true, DBSettings: []string{"work_mem=8MB", "max_connections=200"}}
	cmd := strings.Join(p.dbService()["command"].([]string), " ")
	// Developer settings come last: PostgreSQL uses the last value.
	if !strings.HasSuffix(cmd, "-c jit=off -c work_mem=8MB -c max_connections=200") || !strings.Contains(cmd, "shared_buffers=256MB") {
		t.Errorf("command = %s", cmd)
	}
	m := Params{DB: "mariadb", DBImage: "mariadb:11.4", DBMem: "2g", DBSettings: []string{"innodb_flush_log_at_trx_commit=2"}}
	s := m.dbService()
	if c := s["command"].([]string); !slices.Contains(c, "--innodb_flush_log_at_trx_commit=2") || c[0] != "--innodb-buffer-pool-size=1228M" {
		t.Errorf("mariadb command = %v", c)
	}
	if test := s["healthcheck"].(map[string]any)["test"].([]string); test[1] != "healthcheck.sh" {
		t.Errorf("mariadb healthcheck = %v", test)
	}
}

// lab-carga/montagem.json overrides detection; changing the engine without an image resets to that engine's default image.
func TestRepoSetup(t *testing.T) {
	u := testUpload()
	u.DB = "mysql"
	u.Detection.Setup = json.RawMessage(`{"banco": "pgsql", "cpu_app": "4", "redis": true, "niveis": [10, 50], "variaveis": {"MODO": "carga"}}`)
	p := DefaultParams(u)
	if p.DB != "pgsql" || p.DBImage != "postgres:17-alpine" || p.AppCPU != "4" || !p.Redis || !slices.Equal(p.Levels, []int{10, 50}) || p.Variables["MODO"] != "carga" {
		t.Errorf("montagem não aplicada: %+v", p)
	}
	if err := validate(u, &p); err != nil {
		t.Errorf("montagem válida recusada: %v", err)
	}
}

func TestPartDifferences(t *testing.T) {
	a := Params{}
	a.Normalize("pgsql")
	b := a
	b.DBImage, b.Redis = "postgres:16-alpine", true
	d := strings.Join(PartDifferences(a, b), " | ")
	if !strings.Contains(d, "banco: PostgreSQL 17 → PostgreSQL 16") || !strings.Contains(d, "Redis: desligado → Redis 7") {
		t.Errorf("diferenças = %s", d)
	}
}

// Normalized model as returned by "docker compose config --format json".
const testComposeConfig = `{
  "name": "lab",
  "networks": {"interna": {"name": "lab_interna"}, "proxy": {"name": "proxy-externo", "external": true}},
  "volumes": {"uploads": {"name": "-laravel-uploads"}, "mysql": {"name": "lab_mysql"}},
  "services": {
    "nginx": {"image": "nginx:alpine", "container_name": "meu-nginx", "networks": {"interna": null, "proxy": null},
      "ports": [{"target": 80, "published": "8080"}], "depends_on": {"php": {"condition": "service_started", "required": true}}},
    "php": {"build": {"context": "/projeto", "dockerfile": "Dockerfile"}, "networks": {"interna": null},
      "environment": {"DB_HOST": "mysql", "SENHA": "a$$b"}, "logging": {"driver": "journald"},
      "depends_on": {"mysql": {"condition": "service_started", "required": true}, "cache": {"condition": "service_started", "required": true}}},
    "worker-pdfs": {"build": {"context": "/projeto"}, "command": ["php", "artisan", "queue:work", "--queue=pdfs"], "networks": {"interna": null},
      "deploy": {"resources": {"limits": {"cpus": 0.5, "memory": "268435456"}}}},
    "scheduler": {"build": {"context": "/projeto"}, "command": "php artisan schedule:work", "networks": {"interna": null}},
    "mysql": {"image": "mysql:8.0", "networks": {"interna": null}, "volumes": [
      {"type": "volume", "source": "mysql", "target": "/var/lib/mysql"},
      {"type": "bind", "source": "/projeto/docker/init", "target": "/docker-entrypoint-initdb.d"}]},
    "cache": {"image": "redis:alpine", "networks": {"interna": null}}
  }
}`

func TestClassifyCompose(t *testing.T) {
	var cfg map[string]any
	json.Unmarshal([]byte(testComposeConfig), &cfg)
	info := &ComposeInfo{}
	classifyCompose(cfg, "/projeto", info)
	if info.Entry != "nginx" || info.EntryPort != 80 || info.Artisan != "php" || info.DB != "mysql" || info.Redis != "cache" || info.DBImage != "mysql:8.0" {
		t.Errorf("classificação: %+v", info)
	}
	roles := map[string]string{}
	for _, s := range info.Services {
		roles[s.Name] = s.Role
	}
	if roles["worker-pdfs"] != "worker" || roles["scheduler"] != "agendador" || roles["cache"] != "redis" {
		t.Errorf("papéis = %v", roles)
	}
}

func TestTransformCompose(t *testing.T) {
	var cfg map[string]any
	json.Unmarshal([]byte(testComposeConfig), &cfg)
	p := Params{DB: "mysql", DBImage: "mysql:8.4", DBCPU: "2", DBMem: "1g", AppCPU: "2", AppMem: "1g",
		WebCPU: "1", WebMem: "256m", Worker: true, Scheduler: false, Redis: false,
		ComposeEntry: "nginx", ComposeArtisan: "php", AppPort: 80}
	r, err := transformCompose(cfg, p, composeOptions{CPUSet: "2-5", HostPort: 18600,
		Env: map[string]string{"DB_HOST": "mysql", "APP_KEY": "base64:x$y"}, IniFile: "/trab/php.ini"})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(r.Doc)
	var doc struct {
		Services map[string]map[string]any `json:"services"`
		Volumes  map[string]map[string]any `json:"volumes"`
		Networks map[string]map[string]any `json:"networks"`
	}
	json.Unmarshal(b, &doc)
	sv := doc.Services

	// Database replaced by the lab part; developer's init script remains.
	db := sv["mysql"]
	if db["image"] != "mysql:8.4" || db["environment"].(map[string]any)["MYSQL_DATABASE"] != "app" || db["cpuset"] != "2-5" || db["mem_limit"] != "1g" {
		t.Errorf("banco: %v", db)
	}
	if vols := db["volumes"].([]any); len(vols) != 1 || !strings.Contains(string(mustJSON(vols)), "docker-entrypoint-initdb.d") {
		t.Errorf("volumes do banco: %v", db["volumes"])
	}
	// Redis disabled: service is removed along with dependencies on it.
	if _, ok := sv["cache"]; ok {
		t.Error("Redis deveria ter saído")
	}
	if _, ok := sv["scheduler"]; ok {
		t.Error("agendador desligado deveria ter saído")
	}
	dep := sv["php"]["depends_on"].(map[string]any)
	if _, ok := dep["cache"]; ok || dep["mysql"].(map[string]any)["condition"] != "service_healthy" {
		t.Errorf("depends_on do php: %v", dep)
	}
	// Application variables override compose variables, with $ escaped for compose.
	env := sv["php"]["environment"].(map[string]any)
	if env["APP_KEY"] != "base64:x$$y" || env["SENHA"] != "a$$b" {
		t.Errorf("environment do php: %v", env)
	}
	if _, ok := sv["php"]["logging"]; ok {
		t.Error("logging deveria ter saído")
	}
	// Only the entry service publishes a port, bound to 127.0.0.1.
	if _, ok := sv["php"]["ports"]; ok {
		t.Error("php não deveria publicar porta")
	}
	port := sv["nginx"]["ports"].([]any)[0].(map[string]any)
	if port["host_ip"] != "127.0.0.1" || port["published"] != "18600" || port["target"] != 80.0 {
		t.Errorf("porta da entrada: %v", port)
	}
	if _, ok := sv["nginx"]["container_name"]; ok {
		t.Error("container_name deveria ter saído")
	}
	// Worker keeps its own compose limits and becomes a background service.
	if w := sv["worker-pdfs"]; w["cpus"] != 0.5 || w["mem_limit"] != "256m" || w["deploy"] != nil || w["stop_signal"] != "SIGTERM" {
		t.Errorf("worker: %v", w)
	}
	if !slices.Equal(r.Background, []string{"worker-pdfs"}) || r.Labels["worker-pdfs"] != "worker-pdfs" || r.Labels["php"] != "app" || r.Labels["nginx"] != "web" || r.Labels["mysql"] != "db" {
		t.Errorf("fundo %v rótulos %v", r.Background, r.Labels)
	}
	if r.Limits["app"] != [2]float64{200, 1 << 30} || r.Limits["worker-pdfs"] != [2]float64{50, 256 << 20} {
		t.Errorf("limites: %v", r.Limits)
	}
	vols := sv["php"]["volumes"].([]any)
	if !strings.Contains(string(mustJSON(vols)), "zzz-lab-pecas.ini") {
		t.Errorf("php.ini não montado: %v", vols)
	}
	// Volumes and networks stay in the lab project (no fixed name or external flag).
	if doc.Volumes["uploads"]["name"] != nil || doc.Networks["proxy"]["external"] != nil {
		t.Errorf("volumes %v redes %v", doc.Volumes, doc.Networks)
	}
	if r.Network != "lab_interna" || r.Roles["db"] != "mysql" {
		t.Errorf("rede %q papéis %v", r.Network, r.Roles)
	}
}

// Without a database in compose (deployment using an external DB), the lab adds the database part.
func TestTransformComposeWithoutDB(t *testing.T) {
	cfg := map[string]any{"services": map[string]any{
		"app": map[string]any{"build": map[string]any{"context": "/p"}, "ports": []any{map[string]any{"target": 8000.0}}},
	}}
	p := Params{DB: "pgsql", DBImage: "postgres:17-alpine", DBCPU: "1", DBMem: "1g", AppCPU: "1", AppMem: "1g",
		WebCPU: "1", WebMem: "256m", Redis: true, RedisImage: "redis:7-alpine", RedisCPU: "0.5", RedisMem: "256m",
		ComposeEntry: "app", ComposeArtisan: "app", AppPort: 8000}
	r, err := transformCompose(cfg, p, composeOptions{CPUSet: "0", HostPort: 18600, Env: map[string]string{"DB_HOST": "db"}})
	if err != nil {
		t.Fatal(err)
	}
	sv := r.Doc["services"].(map[string]any)
	if sv["db"] == nil || sv["redis"] == nil {
		t.Fatalf("faltou adicionar banco/Redis: %v", sv)
	}
	dep := sv["app"].(map[string]any)["depends_on"].(map[string]any)
	if dep["db"] == nil || dep["redis"] == nil {
		t.Errorf("app deveria depender do banco e do Redis: %v", dep)
	}
	if r.Roles["web"] != "app" || r.Roles["app"] != "app" || r.Network != "lab_default" {
		t.Errorf("papéis %v rede %q", r.Roles, r.Network)
	}
}

// With docker compose installed, analysis reads a real compose file (including missing .env env_file).
func TestAnalyzeRealCompose(t *testing.T) {
	if err := exec.Command("docker", "compose", "version").Run(); err != nil {
		t.Skip("docker compose indisponível")
	}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte("FROM php:8.4-apache\n"), 0o644)
	// SERVICO and MAQUINA only exist in the deployment .env: without values, empty container_name invalidates compose.
	os.WriteFile(filepath.Join(dir, ".env.example"), []byte("APP_NAME=carteira\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(`x-base: &base
  build: .
  env_file: [.env, .env.production]
services:
  app:
    <<: *base
    container_name: ${SERVICO}
    hostname: ${MAQUINA}
    ports: ["${PORTA}:8443"]
  worker-pdfs:
    <<: *base
    command: php artisan queue:work database --queue=pdfs
`), 0o644)
	info := analyzeCompose(dir)
	if info == nil || info.Error != "" {
		t.Fatalf("análise: %+v", info)
	}
	if info.Entry != "app" || info.Artisan != "app" || info.EntryPort != 8443 || info.DB != "" {
		t.Errorf("análise: %+v", info)
	}
	if _, err := os.Stat(filepath.Join(dir, ".env")); err == nil {
		t.Error("a análise não pode criar .env no código do envio")
	}
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

// When using the project's compose, the lab's worker list is neither used nor required.
func TestValidateComposeWithoutWorkerList(t *testing.T) {
	u := testUpload()
	u.Detection.Compose = &ComposeInfo{File: "compose.yaml", Entry: "app", Artisan: "app", EntryPort: 8443,
		Services: []ComposeService{{Name: "app"}, {Name: "worker-pdfs", Role: "worker"}}}
	p := DefaultParams(u)
	p.Workers = nil
	if p.Environment != EnvCompose || !p.HTTPS || p.AppPort != 8443 {
		t.Errorf("sugestão com compose: %+v", p)
	}
	if err := validate(u, &p); err != nil {
		t.Errorf("compose sem lista de workers recusado: %v", err)
	}
}

// php:*-apache image: PHP processes become MaxRequestWorkers, mounted on entry and artisan services.
func TestApacheConf(t *testing.T) {
	if (Params{}).apacheConf() != "" {
		t.Error("sem processos nem KeepAlive não há o que montar")
	}
	conf := Params{FPMProcesses: 8, NoKeepAlive: true}.apacheConf()
	for _, expected := range []string{"MaxRequestWorkers 8", "ServerLimit 8", "StartServers 2", "MaxSpareServers 4", "KeepAlive Off"} {
		if !strings.Contains(conf, expected) {
			t.Errorf("faltou %q:\n%s", expected, conf)
		}
	}
	var cfg map[string]any
	json.Unmarshal([]byte(testComposeConfig), &cfg)
	p := Params{DB: "mysql", DBImage: "mysql:8.4", DBCPU: "1", DBMem: "1g", AppCPU: "1", AppMem: "1g",
		WebCPU: "1", WebMem: "256m", Worker: true, ComposeEntry: "nginx", ComposeArtisan: "php", AppPort: 80}
	r, err := transformCompose(cfg, p, composeOptions{CPUSet: "0", HostPort: 1, Env: map[string]string{}, ApacheFile: "/trab/apache.conf"})
	if err != nil {
		t.Fatal(err)
	}
	sv := r.Doc["services"].(map[string]any)
	for name, shouldHave := range map[string]bool{"php": true, "nginx": true, "worker-pdfs": false} {
		has := strings.Contains(string(mustJSON(sv[name].(map[string]any)["volumes"])), apacheDest)
		if has != shouldHave {
			t.Errorf("%s: conf do Apache montado = %v, esperado %v", name, has, shouldHave)
		}
	}
}

func TestDetectApache(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte("FROM php:8.5-apache\nEXPOSE 8443\n"), 0o644)
	if d := Detect(dir, t.TempDir()); !d.Apache || d.DockerPort != 8443 {
		t.Errorf("detecção: apache=%v porta=%d", d.Apache, d.DockerPort)
	}
	os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte("FROM php:8.5-fpm-alpine\n"), 0o644)
	if Detect(dir, t.TempDir()).Apache {
		t.Error("php-fpm não é Apache")
	}
}
