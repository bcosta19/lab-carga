package lab

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestRunOriginUsesSelectedBranch(t *testing.T) {
	u := &Upload{File: "principal@1234567"}
	for _, tc := range []struct {
		name string
		run  Run
		want string
	}{
		{"branch reaproveitada", Run{Branch: "outra", Commit: "1234567890"}, "outra@1234567"},
		{"commit curto", Run{Branch: "outra", Commit: "abc"}, "outra@abc"},
		{"envio zip", Run{}, "principal@1234567"},
		{"metadados legados", Run{Branch: "principal"}, "principal@1234567"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := runOrigin(&tc.run, u); got != tc.want {
				t.Fatalf("origem = %q, quer %q", got, tc.want)
			}
		})
	}
}

// Fake docker only logs commands, without touching real containers.
func runnerWithFakeDocker(t *testing.T, db string, restore bool) (*runRunner, func() string) {
	t.Helper()
	dir := t.TempDir()
	logFile := filepath.Join(dir, "comandos.log")
	script := `#!/bin/sh
printf '%s\n' "$*" >> "$LAB_TEST_COMANDOS"
if [ -n "$LAB_TEST_FALHA" ]; then
    case "$*" in
        *"$LAB_TEST_FALHA"*) exit 1 ;;
    esac
fi
`
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("LAB_TEST_COMANDOS", logFile)
	t.Setenv("LAB_TEST_FALHA", "")
	c := &runRunner{
		upload: &Upload{DB: db}, workDir: dir, log: io.Discard,
		composeArgs: []string{"compose", "-p", "lab-teste"},
		p:           Params{Seeder: "LabCargaSeeder", RestoreDB: restore},
	}
	return c, func() string {
		t.Helper()
		b, err := os.ReadFile(logFile)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
}

func TestPrepareDBAnalyzesPostgresBeforeSnapshot(t *testing.T) {
	for _, restore := range []bool{false, true} {
		for _, dockerfile := range []bool{false, true} {
			t.Run(fmt.Sprintf("restaurar=%t/dockerfile=%t", restore, dockerfile), func(t *testing.T) {
				c, commands := runnerWithFakeDocker(t, "pgsql", restore)
				if dockerfile {
					c.p.Environment = EnvDockerfile
				}
				if err := c.prepareDB(context.Background()); err != nil {
					t.Fatal(err)
				}
				log := commands()
				order := []string{"artisan migrate --force", "artisan db:seed --class=LabCargaSeeder --force", "artisan optimize",
					"db psql -U app -d app -v ON_ERROR_STOP=1 -At -F \t -c ANALYZE"}
				if restore {
					order = append(order, "CREATE DATABASE lab_base TEMPLATE app")
				} else if strings.Contains(log, "lab_base") {
					t.Fatalf("snapshot criado sem restauração:\n%s", log)
				}
				prev := -1
				for _, cmd := range order {
					pos := strings.Index(log, cmd)
					if pos <= prev {
						t.Fatalf("comando ausente ou fora de ordem: %q\n%s", cmd, log)
					}
					prev = pos
				}
				if strings.Count(log, "-c ANALYZE") != 1 {
					t.Fatalf("ANALYZE deveria executar uma vez:\n%s", log)
				}
			})
		}
	}
}

func TestPrepareDBAnalyzesPostgresWithoutSeeder(t *testing.T) {
	c, commands := runnerWithFakeDocker(t, "pgsql", false)
	c.p.Seeder = ""
	if err := c.prepareDB(context.Background()); err != nil {
		t.Fatal(err)
	}
	log := commands()
	if strings.Contains(log, "db:seed") || !strings.Contains(log, "-c ANALYZE") {
		t.Fatalf("deveria analisar mesmo sem seeder:\n%s", log)
	}
}

func TestPrepareDBFailsIfAnalyzeFails(t *testing.T) {
	for _, restore := range []bool{false, true} {
		t.Run(fmt.Sprintf("restaurar=%t", restore), func(t *testing.T) {
			c, commands := runnerWithFakeDocker(t, "pgsql", restore)
			t.Setenv("LAB_TEST_FALHA", "-c ANALYZE")
			err := c.prepareDB(context.Background())
			if err == nil || !strings.Contains(err.Error(), "estatísticas do PostgreSQL") {
				t.Fatalf("deveria propagar a falha de ANALYZE, veio %v", err)
			}
			if log := commands(); strings.Contains(log, "lab_base") {
				t.Fatalf("não deveria criar snapshot após falha:\n%s", log)
			}
		})
	}
}

func TestPrepareDBMySQLDoesNotRunPsql(t *testing.T) {
	for _, restore := range []bool{false, true} {
		t.Run(fmt.Sprintf("restaurar=%t", restore), func(t *testing.T) {
			c, commands := runnerWithFakeDocker(t, "mysql", restore)
			if err := c.prepareDB(context.Background()); err != nil {
				t.Fatal(err)
			}
			log := commands()
			if strings.Contains(log, "psql") || strings.Contains(log, "ANALYZE") {
				t.Fatalf("comando PostgreSQL no MySQL:\n%s", log)
			}
			if strings.Contains(log, "mysqldump") != restore {
				t.Fatalf("snapshot MySQL não respeitou a opção de restauração:\n%s", log)
			}
		})
	}
}

// Deploy template (${VAR} values from CI): anything left without a value is omitted, so
// Laravel uses the config/ default instead of the literal "${...}" text.
func TestAppVarsDeployTemplate(t *testing.T) {
	dir := t.TempDir()
	template := `APP_NAME="${APP_NAME}"
APP_LOCALE=${APP_LOCALE}
APP_FALLBACK_LOCALE=en
VITE_APP_NAME="${APP_FALLBACK_LOCALE}"
RECAPTCHA_ENABLED=${RECAPTCHA_ENABLED}
DB_CONNECTION=${DB_CONNECTION}
CACHE_STORE=redis
`
	if err := os.WriteFile(filepath.Join(dir, ".env.example"), []byte(template), 0o644); err != nil {
		t.Fatal(err)
	}
	c := &runRunner{codeDir: dir, upload: &Upload{DB: "pgsql"}, baseURL: "http://web",
		p: Params{AppMem: "1g", Variables: map[string]string{"RECAPTCHA_ENABLED": "false"}}}

	vars, order, warnings := c.appVars()

	for _, k := range []string{"APP_NAME", "APP_LOCALE"} {
		if _, ok := vars[k]; ok || slices.Contains(order, k) {
			t.Errorf("%s deveria ser omitida, veio %q", k, vars[k])
		}
	}
	expected := map[string]string{
		"VITE_APP_NAME":     "en",
		"RECAPTCHA_ENABLED": "false", // provided in the dashboard
		"DB_CONNECTION":     "pgsql",
		"CACHE_STORE":       "database", // without Redis in the environment
	}
	for k, v := range expected {
		if vars[k] != v {
			t.Errorf("%s = %q, esperado %q", k, vars[k], v)
		}
	}
	for _, k := range order {
		if strings.Contains(vars[k], "${") {
			t.Errorf("%s ficou com placeholder: %q", k, vars[k])
		}
	}
	if !strings.Contains(strings.Join(warnings, " "), "APP_LOCALE") {
		t.Errorf("faltou o aviso das variáveis omitidas: %v", warnings)
	}
}

func TestEndpointName(t *testing.T) {
	cases := map[string]map[string]string{
		"GET /usuarios/{id}":        {"name": "GET /usuarios/1961", "method": "GET"},
		"GET /usuarios":             {"name": "http://web/usuarios?page=3", "method": "GET"},
		"POST /inscricao/etapa1":    {"name": "POST /inscricao/etapa1", "method": "POST"},
		"GET /a/{uuid}/b/{id}":      {"url": "https://app:8443/a/0f8fad5b-d9cb-469f-a165-70867728950e/b/7", "method": "GET"},
		"GET fluxo de login":        {"name": "fluxo de login", "method": "GET"},
		"GET /processos/{id}/itens": {"name": "GET /processos/{id}/itens", "method": "GET"},
	}
	for expected, tags := range cases {
		if got := endpointName(tags); got != expected {
			t.Errorf("endpointName(%v) = %q, esperado %q", tags, got, expected)
		}
	}
}

func TestLaravelError(t *testing.T) {
	log := `[2026-10-29 18:26:39] production.ERROR: Carga permitida somente com LAB_CARGA=sim e tabela users vazia. {"exception":"[object] (RuntimeException(code: 0): ...`
	if m := laravelError(log); m != "Carga permitida somente com LAB_CARGA=sim e tabela users vazia." {
		t.Errorf("log: %q", m)
	}
	console := "\n   RuntimeException \n\n  Carga permitida somente com LAB_CARGA=sim.\n\n  at database/seeders/LabCargaSeeder.php:15\n"
	if m := laravelError(console); m != "RuntimeException: Carga permitida somente com LAB_CARGA=sim." {
		t.Errorf("console: %q", m)
	}
}

func TestProjectVariables(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "codigo", "database", "seeders"), 0o755)
	os.MkdirAll(filepath.Join(dir, "cen"), 0o755)
	os.WriteFile(filepath.Join(dir, "codigo", "database", "seeders", "LabCargaSeeder.php"),
		[]byte(`if (env('LAB_CARGA') !== 'sim') {} $n = (int) env('LAB_USUARIOS', 200); $s = env("SENHA", 'password'); env('DB_HOST');`), 0o644)
	os.WriteFile(filepath.Join(dir, "cen", "fila.js"), []byte("const u = parseInt(__ENV.LAB_USUARIOS || '200', 10); const x = __ENV.MODO;"), 0o644)

	vs := projectVariables(filepath.Join(dir, "codigo"), filepath.Join(dir, "cen"))
	names := []string{}
	for _, v := range vs {
		names = append(names, v.Name+"="+v.Default)
	}
	expected := "MODO= LAB_USUARIOS=200 SENHA=password"
	if strings.Join(names, " ") != expected {
		t.Errorf("obtido %q, esperado %q", strings.Join(names, " "), expected)
	}
}

func TestComposeWorkers(t *testing.T) {
	dir := t.TempDir()
	compose := `x-worker-base: &worker-base
  restart: unless-stopped

services:
  app:
    image: app
    deploy:
      resources:
        limits:
          cpus: "0.5"
          memory: 500M

  worker-emails:
    <<: *worker-base
    command: php artisan queue:work database --queue=emails-acesso,emails-notificacoes --tries=3
    deploy:
      resources:
        limits:
          cpus: "0.25"
          memory: 256M

  worker-pdfs:
    command: ["php", "artisan", "queue:work", "--queue=pdfs"]
    mem_limit: 1g

  scheduler:
    command: php artisan schedule:work

volumes:
  dados:
`
	os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(compose), 0o644)
	ws, scheduler := composeWorkers(dir)
	if !scheduler {
		t.Error("agendador não detectado")
	}
	expected := []WorkerQueue{{"emails-acesso,emails-notificacoes", "0.25", "256m"}, {"pdfs", "0.5", "1g"}}
	if !slices.Equal(ws, expected) {
		t.Errorf("workers = %+v, esperado %+v", ws, expected)
	}
	if s := ws[0].Service(0); s != "worker-1-emails-acesso" {
		t.Errorf("Service = %q", s)
	}
}

// Real failures: LabCargaSeeder wrote public/lab-carga/massa.json and the private documents
// (storage/app/private) in the one-off "seed" container. nginx answered 404 for massa.json,
// failing every setup(), and the application answered 404 for every seeded document.
func TestDefaultComposeSharesPublicWithSeed(t *testing.T) {
	c := &runRunner{lab: &Lab{Config: Config{AppPort: 8443}}, e: &Run{}, appImg: "lab-app:t", seedImg: "lab-seed:t", webImg: "lab-web:t",
		p: Params{Environment: EnvDefault, Worker: true, Workers: []WorkerQueue{{"pdfs", "0.5", "512m"}}, Scheduler: true}}
	doc := c.defaultCompose("", "")
	services := doc["services"].(map[string]any)
	for _, name := range []string{"app", "seed", "worker-1-pdfs", "agendador"} {
		vols, _ := services[name].(service)["volumes"].([]any)
		if !slices.Contains(vols, any("publico:/var/www/html/public")) {
			t.Errorf("%s sem public/ compartilhado: %v", name, vols)
		}
		if !slices.Contains(vols, any("arquivos:/var/www/html/storage/app")) {
			t.Errorf("%s sem storage/app compartilhado: %v", name, vols)
		}
	}
	if vols, _ := services["web"].(service)["volumes"].([]any); !slices.Equal(vols, []any{"publico:/var/www/html/public:ro", "arquivos:/var/www/html/storage/app:ro"}) {
		t.Errorf("web volumes = %v", vols)
	}
	for _, v := range []string{"publico", "arquivos"} {
		if _, ok := doc["volumes"].(map[string]any)[v]; !ok {
			t.Errorf("volume %s não declarado: %v", v, doc["volumes"])
		}
	}

	// The project's Dockerfile image serves its own public/; nothing to share.
	c.p.Environment = EnvDockerfile
	doc = c.defaultCompose("", "")
	if _, ok := doc["volumes"]; ok {
		t.Errorf("ambiente dockerfile declarou volumes: %v", doc["volumes"])
	}
	if vols, ok := doc["services"].(map[string]any)["app"].(service)["volumes"]; ok {
		t.Errorf("ambiente dockerfile montou volumes no app: %v", vols)
	}
}

// Real failure: workers ran as root (image default) on the storage volume shared with
// PHP-FPM (www-data). The worker that created storage/app/private/pdfs first left it
// closed to the application and the requests that saved there answered 500.
func TestDefaultComposeRunsBackgroundAsFPMUser(t *testing.T) {
	c := &runRunner{lab: &Lab{Config: Config{AppPort: 8443}}, e: &Run{}, appImg: "lab-app:t", seedImg: "lab-seed:t", webImg: "lab-web:t",
		p: Params{Environment: EnvDefault, Worker: true, Workers: []WorkerQueue{{"pdfs", "0.5", "512m"}}, Scheduler: true}}
	services := c.defaultCompose("", "")["services"].(map[string]any)
	for _, name := range []string{"worker-1-pdfs", "agendador"} {
		if got := services[name].(service)["user"]; got != "www-data" {
			t.Errorf("%s user = %v, esperado www-data", name, got)
		}
	}
	// Neighbors keep the image's defaults: the app has its own entrypoint (chown) and the
	// seed needs root to write the files that are handed over afterwards.
	for _, name := range []string{"app", "seed", "db", "web"} {
		if u, ok := services[name].(service)["user"]; ok {
			t.Errorf("%s ganhou user %v", name, u)
		}
	}

	// The project's own image brings its users: nothing is forced.
	c.p.Environment = EnvDockerfile
	services = c.defaultCompose("", "")["services"].(map[string]any)
	for _, name := range []string{"worker-1-pdfs", "agendador"} {
		if u, ok := services[name].(service)["user"]; ok {
			t.Errorf("imagem do projeto: %s ganhou user %v", name, u)
		}
	}
}

// The seed container runs as root: what it writes in storage/app goes to www-data, or
// PHP-FPM could not save uploads in the same folders.
func TestSeedHandsStorageToPHP(t *testing.T) {
	chown := "exec -T app chown -R www-data:www-data /var/www/html/storage/app"
	for _, tc := range []struct {
		name, env, fail string
		want            bool
	}{
		{"padrao", EnvDefault, "", true},
		{"seeder falhou", EnvDefault, "db:seed", false},
		{"dockerfile", EnvDockerfile, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, commands := runnerWithFakeDocker(t, "pgsql", false)
			c.p.Environment = tc.env
			t.Setenv("LAB_TEST_FALHA", tc.fail)
			err := c.prepareDB(context.Background())
			if (err != nil) != (tc.fail != "") {
				t.Fatalf("erro inesperado: %v", err)
			}
			log := commands()
			pos := strings.Index(log, chown)
			if (pos >= 0) != tc.want {
				t.Fatalf("chown esperado=%t:\n%s", tc.want, log)
			}
			if tc.want && (pos < strings.Index(log, "run --rm seed") || pos > strings.Index(log, "artisan optimize")) {
				t.Fatalf("chown fora de ordem:\n%s", log)
			}
		})
	}
}

func TestWrapperRamp(t *testing.T) {
	c := &runRunner{scenDir: t.TempDir()}
	name, err := c.wrapper(k6Load{Flows: []string{"fila"}, VUs: []int{10}, Duration: "30s", Ramp: 10}, "fila-10vus-resumo.json")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(c.scenDir, name))
	if !strings.Contains(string(b), "executor: 'ramping-vus', startVUs: 1, stages: [{ duration: '10s', target: 10 }, { duration: '30s', target: 10 }]") {
		t.Errorf("rampa não aplicada:\n%s", b)
	}
	name, _ = c.wrapper(k6Load{Flows: []string{"fila"}, VUs: []int{10}, Duration: "30s"}, "fila-10vus-resumo.json")
	b, _ = os.ReadFile(filepath.Join(c.scenDir, name))
	if !strings.Contains(string(b), "executor: 'constant-vus', vus: 10, duration: '30s'") {
		t.Errorf("sem rampa deveria ser constant-vus:\n%s", b)
	}
	if !strings.Contains(string(b), "'/resultados/fila-10vus-resumo.json'") || !strings.Contains(string(b), "(r * 100).toFixed(1) + '%'") {
		t.Errorf("resumo da rodada ausente:\n%s", b)
	}
}

func TestSplitByWeight(t *testing.T) {
	p := Params{Scenarios: []string{"login", "busca", "pedido"}}
	for _, tc := range []struct {
		weights map[string]int
		vus     int
		want    []int
	}{
		{nil, 3, []int{1, 1, 1}},
		{nil, 10, []int{4, 3, 3}},
		{nil, 800, []int{267, 267, 266}},
		{map[string]int{"login": 1, "busca": 8, "pedido": 1}, 10, []int{1, 8, 1}},
		{map[string]int{"login": 1, "busca": 98, "pedido": 1}, 5, []int{1, 3, 1}},
		{map[string]int{"login": 3, "busca": 1}, 7, []int{4, 2, 1}},
	} {
		p.Weights = tc.weights
		got, sum := p.SplitByWeight(tc.vus), 0
		for _, v := range got {
			sum += v
		}
		if !slices.Equal(got, tc.want) || sum != tc.vus {
			t.Errorf("pesos %v, %d usuários: %v (soma %d), esperado %v", tc.weights, tc.vus, got, sum, tc.want)
		}
	}
}

func TestMixedWrapper(t *testing.T) {
	c := &runRunner{scenDir: t.TempDir(), p: Params{Scenarios: []string{"login", "busca-produto"}, Weights: map[string]int{"busca-produto": 3},
		Duration: "1m", Ramp: 10, Profile: ProfileMixed}}
	load := c.roundLoad(MixedScenario, 8)
	if !slices.Equal(load.VUs, []int{2, 6}) {
		t.Fatalf("divisão = %v", load.VUs)
	}
	name, err := c.wrapper(load, "misto-8vus-resumo.json")
	if err != nil {
		t.Fatal(err)
	}
	if name != "_lab_misto_8.js" {
		t.Errorf("nome = %q", name)
	}
	b, _ := os.ReadFile(filepath.Join(c.scenDir, name))
	js := string(b)
	for _, want := range []string{
		`import * as f0 from "./login.js";`,
		`import * as f1 from "./busca-produto.js";`,
		"export function lab_0_login(data) { return f0.default(f0.setup ? data[0] : undefined); }",
		"export function lab_1_busca_produto(data) { return f1.default(f1.setup ? data[1] : undefined); }",
		`"login": { exec: 'lab_0_login', executor: 'ramping-vus', startVUs: 1, stages: [{ duration: '10s', target: 2 }, { duration: '1m', target: 2 }]`,
		`"busca-produto": { exec: 'lab_1_busca_produto', executor: 'ramping-vus', startVUs: 1, stages: [{ duration: '10s', target: 6 }, { duration: '1m', target: 6 }]`,
		"export function setup() { return [f0.setup ? f0.setup() : undefined, f1.setup ? f1.setup() : undefined]; }",
		"if (f1.teardown) f1.teardown(f1.setup ? data[1] : undefined);",
		"const base = Object.assign({}, f0.options || {}, f1.options || {});",
		"'/resultados/misto-8vus-resumo.json'",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("faltou %q em:\n%s", want, js)
		}
	}
	// Flows with a single user also ramp up, so every flow ends together.
	c.p.Weights = map[string]int{"busca-produto": 99}
	name, _ = c.wrapper(c.roundLoad(MixedScenario, 8), "misto-8vus-resumo.json")
	b, _ = os.ReadFile(filepath.Join(c.scenDir, name))
	if !strings.Contains(string(b), `"login": { exec: 'lab_0_login', executor: 'ramping-vus', startVUs: 1, stages: [{ duration: '10s', target: 1 }, { duration: '1m', target: 1 }]`) {
		t.Errorf("fluxo com 1 usuário deveria ter rampa:\n%s", b)
	}
	if strings.Contains(js, "export *") {
		t.Errorf("o misto não pode reexportar os módulos (default ambíguo):\n%s", js)
	}
}

func TestSpikeStages(t *testing.T) {
	for _, tc := range []struct {
		vus, duration, ramp int
		want                string
	}{
		{100, 60, 10, "startVUs: 1, stages: [{ duration: '10s', target: 20 }, { duration: '20s', target: 20 }, { duration: '10s', target: 100 }, { duration: '10s', target: 100 }, { duration: '10s', target: 20 }, { duration: '10s', target: 20 }]"},
		{50, 30, 0, "startVUs: 10, stages: [{ duration: '10s', target: 10 }, { duration: '10s', target: 50 }, { duration: '10s', target: 10 }]"},
		{3, 300, 0, "startVUs: 1, stages: [{ duration: '100s', target: 1 }, { duration: '10s', target: 3 }, { duration: '90s', target: 3 }, { duration: '10s', target: 1 }, { duration: '90s', target: 1 }]"},
	} {
		if got := spikeStages(tc.vus, tc.duration, tc.ramp); got != tc.want {
			t.Errorf("spikeStages(%d, %d, %d) =\n%s\nesperado\n%s", tc.vus, tc.duration, tc.ramp, got, tc.want)
		}
	}
	c := &runRunner{scenDir: t.TempDir(), p: Params{Scenarios: []string{"fila"}, Duration: "1m", Profile: ProfileSpike}}
	name, err := c.wrapper(c.roundLoad("fila", 100), "fila-100vus-resumo.json")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(c.scenDir, name))
	if !strings.Contains(string(b), "carga: { executor: 'ramping-vus', startVUs: 20, stages: [{ duration: '20s', target: 20 }, { duration: '10s', target: 100 }") {
		t.Errorf("pico não aplicado:\n%s", b)
	}
	// Warmups stay constant, without spike or mix.
	if w := warmupLoad("fila", 100); w.Spike || w.Ramp != 0 || w.VUs[0] != 2 || w.Duration != "15s" {
		t.Errorf("aquecimento = %+v", w)
	}
}

func TestValidateProfile(t *testing.T) {
	u := &Upload{DB: "mysql", Detection: Detection{Scenarios: []string{"login", "busca", "pedido"}, SuggestedPHP: "8.4", DockerPort: 80}}
	for _, tc := range []struct {
		profile string
		levels  []int
		weights map[string]int
		ok      bool
	}{
		{"", []int{1, 5}, nil, true},
		{ProfileStairs, []int{1, 5}, nil, true},
		{ProfileSpike, []int{10, 50}, nil, true},
		{ProfileMixed, []int{3, 30}, map[string]int{"busca": 5}, true},
		{ProfileMixed, []int{2, 30}, nil, false},
		{ProfileMixed, []int{3}, map[string]int{"busca": 0}, false},
		{ProfileMixed, []int{3}, map[string]int{"busca": 101}, false},
		{ProfileSoak, []int{50}, nil, true},
		{ProfileSoak, []int{50, 100}, nil, false},
		{"rajada", []int{1}, nil, false},
	} {
		p := DefaultParams(u)
		p.Profile, p.Levels, p.Weights = tc.profile, tc.levels, tc.weights
		if err := validate(u, &p); (err == nil) != tc.ok {
			t.Errorf("perfil %q níveis %v pesos %v: %v", tc.profile, tc.levels, tc.weights, err)
		}
	}
	p := DefaultParams(u)
	p.Profile, p.Duration, p.Weights = ProfileStairs, "60m", map[string]int{"busca": 2}
	if err := validate(u, &p); err != nil || p.Weights != nil {
		t.Errorf("60m deveria valer e os pesos sumir fora do misto: %v %v", err, p.Weights)
	}
	p.Duration = "61m"
	if validate(u, &p) == nil {
		t.Error("aceitou mais de 60m")
	}
	// Repeated flows (montagem.json written by an agent) run once each, in the first order.
	p = DefaultParams(u)
	p.Profile, p.Levels, p.Scenarios = ProfileMixed, []int{3}, []string{"busca", "login", "busca", "pedido", "login"}
	if err := validate(u, &p); err != nil || !slices.Equal(p.Scenarios, []string{"busca", "login", "pedido"}) {
		t.Errorf("cenários repetidos: %v %v", err, p.Scenarios)
	}
}

func TestRoundScenarios(t *testing.T) {
	p := Params{Scenarios: []string{"login", "busca"}, Levels: []int{5, 10}, Duration: "1m"}
	if got := p.RoundScenarios(); !slices.Equal(got, []string{"login", "busca"}) {
		t.Errorf("escada (vazio) = %v", got)
	}
	p.Profile = ProfileMixed
	if got := p.RoundScenarios(); !slices.Equal(got, []string{MixedScenario}) {
		t.Errorf("misto = %v", got)
	}
	steps := expectedSteps(p)
	if len(steps) != 3+2+1 || steps[3].Name != "misto · 5 usuários" || steps[4].Name != "misto · 10 usuários" {
		t.Errorf("etapas do misto: %+v", steps)
	}
}

// Connection wait time (http_req_blocked) is added to request duration: without
// KeepAlive, server queueing shows up there rather than in http_req_duration.
func TestReadLevelAddsConnectionWait(t *testing.T) {
	dir := t.TempDir()
	f, _ := os.Create(filepath.Join(dir, "x-1vus.json.gz"))
	gz := gzip.NewWriter(f)
	point := func(metric, timeStr string, val float64) {
		fmt.Fprintf(gz, `{"metric":%q,"type":"Point","data":{"time":%q,"value":%v,"tags":{"name":"GET /login","method":"GET","status":"200","expected_response":"true"}}}`+"\n", metric, timeStr, val)
	}
	point("http_req_duration", "t1", 100)
	point("http_req_blocked", "t1", 900)
	point("http_req_duration", "t2", 50)
	point("http_req_blocked", "t2", 0)
	gz.Close()
	f.Close()
	n, err := readLevel(dir, "x-1vus", 1, 60, steadyWindow{}, defaultTargets, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if n.Max != 1000 || n.P50 != 50 || n.ConnectP95 != 900 {
		t.Errorf("max=%v p50=%v connectP95=%v", n.Max, n.P50, n.ConnectP95)
	}
	if n.StatusP95 == LevelOK {
		t.Error("com 1 s de espera pela conexão o p95 não pode estar dentro da meta de 500 ms")
	}
}

// Real failure: two HTTP 500 responses logged their exception (LOG_CHANNEL=stderr) at the
// start of the run, then php-fpm wrote an access line for each of the thousands of requests
// that followed. The last 300 lines were all access lines and app.log had no error.
func TestSaveAppLogsKeepsErrorsAmongAccessLines(t *testing.T) {
	dir := t.TempDir()
	script := `#!/bin/sh
case "$*" in
    *"--tail"*) echo "docker logs não deve limitar com --tail" >&2; exit 1 ;;
esac
echo 'app-1  | [2026-11-15 03:31:10] production.ERROR: SQLSTATE[42501]: Insufficient privilege {"exception":"[object] (Illuminate\\Database\\QueryException)'
echo 'app-1  | [stacktrace]'
echo 'app-1  | #0 /var/www/html/vendor/laravel/framework/src/Illuminate/Database/Connection.php(822): Illuminate\Database\Connection->runQueryCallback()'
echo 'app-1  | "}'
echo 'app-1  | 172.23.0.4 -  15/Nov/2026:03:31:11 +0000 "POST /index.php" 500'
i=0
while [ $i -lt 5000 ]; do
    echo 'app-1  | 172.23.0.4 -  15/Nov/2026:03:33:54 +0000 "GET /index.php" 200'
    i=$((i+1))
done
echo 'app-1  | 172.23.0.4 -  15/Nov/2026:03:33:55 +0000 "GET /index.php" 302'
echo 'web-1  | 10.0.0.1 - - [15/Nov/2026:03:33:55 +0000] "GET /api HTTP/1.1" 200 12 "-" "k6/1.0"'
echo 'worker-1-pdfs-1  | [2026-11-15 03:33:56][1] Processing: App\Jobs\GeneratePdf'
echo 'worker-1-pdfs-1  | [2026-11-15 03:33:57][1] Failed:     App\Jobs\GeneratePdf'
`
	os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0o755)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	c := &runRunner{outDir: dir, log: io.Discard, composeArgs: []string{"compose", "-p", "lab-teste"}, background: []string{"worker-1-pdfs"}}
	c.saveAppLogs()
	b, err := os.ReadFile(filepath.Join(dir, "app.log"))
	if err != nil {
		t.Fatal(err)
	}
	log := string(b)
	for _, want := range []string{"production.ERROR: SQLSTATE[42501]", "[stacktrace]", "#0 /var/www/html/vendor", "\"POST /index.php\" 500", "Failed:     App", "Processing: App"} {
		if !strings.Contains(log, want) {
			t.Errorf("app.log perdeu %q:\n%.600s", want, log)
		}
	}
	if n := strings.Count(log, "GET /index.php"); n != 0 {
		t.Errorf("app.log manteve %d linhas de acesso bem-sucedidas", n)
	}
	if strings.Contains(log, "GET /api HTTP/1.1") {
		t.Error("app.log manteve a linha de acesso do nginx/Apache")
	}
	if !strings.Contains(log, "5002 linhas de acesso") {
		t.Errorf("sem o aviso de linhas omitidas:\n%.300s", log)
	}
}

// Neighbors: successful access lines are dropped, 4xx/5xx and anything else stay; a log
// longer than the limit keeps the first and the last lines.
func TestFilterAppLog(t *testing.T) {
	for line, access := range map[string]bool{
		`app-1  | 172.23.0.4 -  15/Nov/2026:03:33:54 +0000 "GET /index.php" 200`:                  true,
		`app-1  | 172.23.0.4 -  15/Nov/2026:03:33:54 +0000 "GET /index.php?a=1" 304`:              true,
		`app-1  | 172.23.0.4 -  15/Nov/2026:03:33:54 +0000 "GET /index.php" 404`:                  false,
		`app-1  | 172.23.0.4 -  15/Nov/2026:03:33:54 +0000 "GET /index.php" 500`:                  false,
		`web-1  | 10.0.0.1 - - [15/Nov/2026:03:33:55 +0000] "GET / HTTP/1.1" 200 12 "-" "k6/1.0"`: true,
		`web-1  | 10.0.0.1 - - [15/Nov/2026:03:33:55 +0000] "GET / HTTP/1.1" 502 12 "-" "k6/1.0"`: false,
		`app-1  | [2026-11-15 03:33:54] production.ERROR: GET /index.php 200`:                     false,
		`app-1  | NOTICE: PHP message: PHP Warning:  Undefined variable`:                          false,
	} {
		if got := isSuccessfulAccess(line); got != access {
			t.Errorf("isSuccessfulAccess(%q) = %v", line, got)
		}
	}

	var in strings.Builder
	for i := 0; i < appLogHead+appLogTail+100; i++ {
		fmt.Fprintf(&in, "app-1  | linha %d\n", i)
	}
	out, err := filterAppLog(strings.NewReader(in.String()))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"| linha 0\n", "| linha 499\n", "100 linhas do meio", "| linha 600\n", fmt.Sprintf("| linha %d\n", appLogHead+appLogTail+99)} {
		if !strings.Contains(out, want) {
			t.Errorf("faltou %q", want)
		}
	}
	if strings.Contains(out, "| linha 500\n") || strings.Contains(out, "| linha 599\n") {
		t.Error("manteve linhas do meio que deveriam sair")
	}
}

// Real failure (execução 20261115-012502): level 1 approved appeals and deleted the
// superseded documents of the requerimentos from storage/app. The restored database of
// levels 2..4 pointed to them again, but the files were gone and the downloads answered
// 404 (0.06-0.10% of errors in every level after the first).
func TestRestoreStateBringsFilesBackBeforeEveryLevel(t *testing.T) {
	const (
		snapshot = "sh -c set -e; rm -rf /tmp/lab-base-arquivos; cp -a /var/www/html/storage/app/. /tmp/lab-base-arquivos"
		restore  = "sh -c set -e; find /var/www/html/storage/app -mindepth 1 -delete; cp -a /tmp/lab-base-arquivos/. /var/www/html/storage/app"
		dbCopy   = "CREATE DATABASE lab_base TEMPLATE app"
		dbBack   = "CREATE DATABASE app TEMPLATE lab_base"
	)
	c, commands := runnerWithFakeDocker(t, "pgsql", true)
	c.p.Worker, c.p.Workers = true, []WorkerQueue{{"pdfs", "0.5", "512m"}}
	c.background = []string{"worker-1-pdfs"}
	var out bytes.Buffer
	c.log = &out
	ctx := context.Background()

	if err := c.prepareDB(ctx); err != nil {
		t.Fatal(err)
	}
	log := commands()
	if strings.Count(log, snapshot) != 1 {
		t.Fatalf("o snapshot dos arquivos deveria rodar uma vez:\n%s", log)
	}
	// After the seed and the chown to www-data, before the database snapshot.
	if !(strings.Index(log, "chown -R www-data:www-data") < strings.Index(log, snapshot) && strings.Index(log, snapshot) < strings.Index(log, dbCopy)) {
		t.Fatalf("snapshot dos arquivos fora de ordem:\n%s", log)
	}

	for level := 1; level <= 3; level++ {
		if err := c.restoreState(ctx); err != nil {
			t.Fatal(err)
		}
	}
	log = commands()
	if strings.Count(log, snapshot) != 1 || strings.Count(log, restore) != 3 || strings.Count(log, dbBack) != 3 {
		t.Fatalf("esperado 1 snapshot, 3 restaurações de arquivos e do banco:\n%s", log)
	}
	// Each level: workers stopped, then database, then files, then workers back.
	rest := log[strings.Index(log, "stop -t 70"):]
	prev := -1
	for _, cmd := range []string{"stop -t 70 worker-1-pdfs", dbBack, restore, "start worker-1-pdfs"} {
		pos := strings.Index(rest, cmd)
		if pos <= prev {
			t.Fatalf("comando ausente ou fora de ordem: %q\n%s", cmd, rest)
		}
		prev = pos
	}
	if got := strings.Count(out.String(), "Restaurando o banco e os arquivos"); got != 3 {
		t.Fatalf("passo 'Restaurando o banco e os arquivos' = %d vez(es):\n%s", got, out.String())
	}
}

// A file restore that fails aborts the round: a level on deleted or leftover files would
// report the same misleading 404s the restore exists to prevent.
func TestRestoreStateFailsWhenFilesCannotBeRestored(t *testing.T) {
	c, _ := runnerWithFakeDocker(t, "pgsql", true)
	var out bytes.Buffer
	c.log = &out
	if err := c.prepareDB(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LAB_TEST_FALHA", "cp -a /tmp/lab-base-arquivos/.")
	err := c.restoreState(context.Background())
	if err == nil || !strings.Contains(err.Error(), "falha ao restaurar os arquivos da aplicação") {
		t.Fatalf("erro = %v", err)
	}
	if !strings.Contains(out.String(), "aviso: não foi possível restaurar os arquivos de /var/www/html/storage/app") {
		t.Fatalf("sem aviso no log:\n%s", out.String())
	}
}

// If the snapshot of the files fails the run goes on as before (database only), with a
// warning, and the levels do not try to restore a snapshot that does not exist.
func TestSnapshotFilesFailureFallsBackToDatabaseOnly(t *testing.T) {
	c, commands := runnerWithFakeDocker(t, "pgsql", true)
	var out bytes.Buffer
	c.log = &out
	t.Setenv("LAB_TEST_FALHA", "cp -a /var/www/html/storage/app/.")
	if err := c.prepareDB(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "aviso: não foi possível guardar os arquivos de /var/www/html/storage/app") {
		t.Fatalf("sem aviso no log:\n%s", out.String())
	}
	if err := c.restoreState(context.Background()); err != nil {
		t.Fatal(err)
	}
	log := commands()
	if strings.Contains(log, "find /var/www/html/storage/app") || !strings.Contains(log, "CREATE DATABASE app TEMPLATE lab_base") {
		t.Fatalf("deveria restaurar só o banco:\n%s", log)
	}
	if !strings.Contains(out.String(), "==> ") || strings.Contains(out.String(), "Restaurando o banco e os arquivos") {
		t.Fatalf("passo deveria ser só do banco:\n%s", out.String())
	}
}

// Neighbors that keep today's behavior: the project's own image/compose (the lab does not
// manage its storage) and a run that does not restore the database.
func TestFilesAreNotSnapshotOutsideStandardEnvironment(t *testing.T) {
	for _, tc := range []struct {
		name, env string
		restore   bool
	}{
		{"dockerfile", EnvDockerfile, true},
		{"compose", EnvCompose, true},
		{"sem restaurar o banco", EnvDefault, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, commands := runnerWithFakeDocker(t, "pgsql", tc.restore)
			c.p.Environment = tc.env
			if err := c.prepareDB(context.Background()); err != nil {
				t.Fatal(err)
			}
			if tc.restore {
				if err := c.restoreState(context.Background()); err != nil {
					t.Fatal(err)
				}
			}
			if log := commands(); strings.Contains(log, "lab-base-arquivos") || strings.Contains(log, "-mindepth") {
				t.Fatalf("não deveria copiar nem restaurar arquivos:\n%s", log)
			}
		})
	}
}
