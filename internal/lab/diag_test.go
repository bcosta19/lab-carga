package lab

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeRun saves a run with the given levels of the misto scenario in a test lab.
func writeRun(t *testing.T, l *Lab, id string, levels []int) (*Run, string) {
	t.Helper()
	e := &Run{ID: id, Params: Params{Scenarios: []string{"login"}, Levels: levels, Duration: "2m", Ramp: 20,
		Profile: ProfileMixed, Targets: Targets{P95Ms: 2000, ErrorsPct: 0, ChecksPct: 99, MaxMs: 10000}},
		Limits: map[string][2]float64{"app": {100, 1 << 30}}}
	dir := l.RunDir(e.ID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := l.Save(e); err != nil {
		t.Fatal(err)
	}
	return e, dir
}

func findingWith(r *Report, title string) *Finding {
	for i := range r.Findings {
		if strings.Contains(r.Findings[i].Title, title) {
			return &r.Findings[i]
		}
	}
	return nil
}

// Real run 20261115-095310-portal-exemplo (84 users): five POST /auth/login stuck for
// ~55 s answered 500 with no exception in the report. The application log of the round
// had the cause: StructuredLogger logging a slow query read auth()->id(), which ran
// another query, which was slow and logged again, until memory ran out. The report now
// names the recursion and the fatal error on the 84-user level; the 42-user level, with
// a clean log, keeps no such finding.
func TestReportNamesRecursionBehindStuckLogins(t *testing.T) {
	l := testLab(t)
	e, dir := writeRun(t, l, "20261115-095310-portal-exemplo", []int{42, 84})
	writeCollection(t, dir, "misto-42vus", request("POST /auth/login", 300, true, ""))
	writeCollection(t, dir, "misto-84vus", request("POST /auth/login", 300, true, ""),
		request("POST /auth/login", 55000, false, ""))
	incident, err := os.ReadFile("testdata/incidente-login-recursao-app.log")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "misto-84vus-app.log"), incident, 0o644); err != nil {
		t.Fatal(err)
	}

	r, err := l.GenerateReport(e, 1)
	if err != nil {
		t.Fatal(err)
	}
	clean, stuck := r.Scenarios[0].Levels[0], r.Scenarios[0].Levels[1]
	if clean.PHP != nil {
		t.Fatalf("nível sem log ganhou diagnóstico: %+v", clean.PHP)
	}
	php := stuck.PHP
	if php == nil || len(php.Fatal) != 1 || php.Fatal[0].N != 5 ||
		php.Fatal[0].Name != "Fatal error: Allowed memory size of 268435456 bytes exhausted in vendor/nesbot/carbon/src/Carbon/Traits/Creator.php on line 247" {
		t.Fatalf("erros fatais: %+v", php)
	}
	if len(php.Slow) != 1 {
		t.Fatalf("a recursão pega em profundidades diferentes deve virar um grupo só: %+v", php.Slow)
	}
	s := php.Slow[0]
	if s.Request != "POST /auth/login" || s.Source != "aplicacao" || s.Processes != 5 || s.Records != 23 || s.MaxSec != 50.1 || s.Cycle == 0 {
		t.Fatalf("pilha lenta: %+v", s)
	}
	if !strings.Contains(strings.Join(s.CycleFrames, "\n"), "App\\Support\\StructuredLogger::baseContext @ app/Support/StructuredLogger.php:40") {
		t.Fatalf("o ciclo deve apontar o código do projeto: %q", s.CycleFrames)
	}

	fatal := findingWith(r, "Erro fatal do PHP")
	if fatal == nil || fatal.Level != LevelCritical || !strings.HasSuffix(fatal.Title, "com 84 usuários") ||
		!strings.Contains(fatal.Detail, "5 ocorrências: Fatal error: Allowed memory size") || !strings.Contains(fatal.Suggestion, "memory_limit") {
		t.Fatalf("achado do erro fatal: %+v", fatal)
	}
	rec := findingWith(r, "Possível recursão em POST /auth/login")
	if rec == nil || rec.Level != LevelWarning || !strings.Contains(rec.Detail, "app/Support/StructuredLogger.php:50") ||
		!strings.Contains(rec.Detail, "5 processos PHP ficaram até 50,1 s") {
		t.Fatalf("achado da recursão: %+v", rec)
	}
}

// PHP-FPM slowlog as php:8.4-fpm writes it with SYS_PTRACE (the master warns about the
// child, then dumps its stack), and a request killed by request_terminate_timeout. A
// recursion that ends (log() three levels deep, then handle()) is not reported as endless.
func TestParsePHPLogReadsFPMSlowlog(t *testing.T) {
	log := strings.Join([]string{
		`app-1  | [16-Nov-2026 13:30:17] WARNING: [pool www] child 13, script '/var/www/html/public/index.php' (request: "POST /index.php") executing too slow (2.576680 sec), logging`,
		`app-1  | [16-Nov-2026 13:30:17] NOTICE: child 13 stopped for tracing`,
		`app-1  | [16-Nov-2026 13:30:17] NOTICE: about to trace 13`,
		`app-1  | `,
		`app-1  | [16-Nov-2026 13:30:17]  [pool www] pid 13`,
		`app-1  | script_filename = /var/www/html/public/index.php`,
		`app-1  | [0x00007f2799e14290] sleep() /var/www/html/app/Services/Relatorio.php:2`,
		`app-1  | [0x00007f2799e14220] log() /var/www/html/app/Services/Relatorio.php:2`,
		`app-1  | [0x00007f2799e141b0] log() /var/www/html/app/Services/Relatorio.php:2`,
		`app-1  | [0x00007f2799e14140] log() /var/www/html/app/Services/Relatorio.php:2`,
		`app-1  | [0x00007f2799e140d0] log() /var/www/html/app/Services/Relatorio.php:3`,
		`app-1  | [0x00007f2799e14070] handle() /var/www/html/app/Http/Controllers/RelatorioController.php:4`,
		`app-1  | [16-Nov-2026 13:30:17] NOTICE: finished trace of 13`,
		`app-1  | [16-Nov-2026 13:31:20] WARNING: [pool www] child 14, script '/var/www/html/public/index.php' (request: "GET /index.php") execution timed out (60.012 sec), terminating`,
		`app-1  | [16-Nov-2026 13:31:20] WARNING: [pool www] child 14 exited on signal 9 (SIGKILL) after 75.2 seconds from start`,
	}, "\n")
	r := parsePHPLog(strings.NewReader(log))
	if r == nil || len(r.Slow) != 1 {
		t.Fatalf("slowlog: %+v", r)
	}
	s := r.Slow[0]
	if s.Request != "POST /index.php" || s.Source != "php-fpm" || s.MaxSec != 2.57668 || len(s.Frames) != 6 ||
		s.Frames[0] != "sleep() app/Services/Relatorio.php:2" || s.Cycle != 0 {
		t.Fatalf("pilha do slowlog: %+v", s)
	}
	if len(r.Killed) != 2 || r.Killed[0].Name != `"GET /index.php" passou do tempo máximo e foi encerrado` ||
		r.Killed[1].Name != "processo encerrado pelo sinal 9 (SIGKILL)" {
		t.Fatalf("processos encerrados: %+v", r.Killed)
	}
	if parsePHPLog(strings.NewReader("app-1  | [16-Nov-2026 13:30:17] NOTICE: [pool www] child 494 started\n")) != nil {
		t.Fatal("log sem nada relevante deve dar nil")
	}
}

// The round log is read from the start of the measurement, for the app and the workers,
// without the access lines of successful requests.
func TestSaveRoundLogReadsMeasuredWindow(t *testing.T) {
	logs := "app-1  | 172.18.0.5 -  16/Nov/2026:10:00:01 +0000 \"GET /index.php\" 200\n" +
		"app-1  | NOTICE: PHP message: PHP Fatal error:  Maximum execution time of 60 seconds exceeded in /var/www/html/app/X.php on line 9\n"
	c, commands := fakeDBDocker(t, "pgsql", map[string]string{"logs --no-color --since": logs})
	c.background = []string{"worker-1-pdfs"}
	c.saveRoundLog(context.Background(), "misto-84vus")
	if !strings.Contains(commands(), "logs --no-color --since 2026-11-14T10:00:00Z app worker-1-pdfs") {
		t.Fatalf("janela ou serviços errados:\n%s", commands())
	}
	b, err := os.ReadFile(filepath.Join(c.outDir, "misto-84vus-app.log"))
	if err != nil || strings.Contains(string(b), `"GET /index.php" 200`) || !strings.Contains(string(b), "Maximum execution time") {
		t.Fatalf("log da rodada: %q %v", b, err)
	}
	r := readPHPLog(filepath.Join(c.outDir, "misto-84vus-app.log"))
	if r == nil || len(r.Fatal) != 1 || r.Fatal[0].Name != "Fatal error: Maximum execution time of 60 seconds exceeded in app/X.php on line 9" {
		t.Fatalf("erro fatal da rodada: %+v", r)
	}
}

// What the samplers write during a round, summarized: a session waiting for a lock held
// by a transaction left open, and two PHP processes stuck without CPU waiting on the network.
func TestDatabaseWaitsAndStuckProcessesInReport(t *testing.T) {
	l := testLab(t)
	e, dir := writeRun(t, l, "20261116-100000-carteira", []int{84})
	writeCollection(t, dir, "misto-84vus", request("POST /auth/login", 12000, true, ""))
	files := map[string]string{
		"misto-84vus-banco-esperas.tsv": dbWaitsHeader + "\n" +
			"10:00:05\t311\tactive\tLock\ttransactionid\t6.2\t6.3\t1\tupdate \"users\" set \"failed_login_attempts\" = $1 where \"id\" = 42\n" +
			"10:00:05\t312\tidle in transaction\tClient\tClientRead\t9.0\t9.1\t0\tselect * from \"users\" where \"id\" = 42 for update\n" +
			"10:00:10\t311\tactive\tLock\ttransactionid\t11.2\t11.3\t1\tupdate \"users\" set \"failed_login_attempts\" = $1 where \"id\" = 42\n",
		"misto-84vus-banco-log.txt": "2026-11-16 10:00:06 UTC [311] LOG:  process 311 still waiting for ShareLock on transaction 900 after 1000.1 ms\n",
		"misto-84vus-php-presos.tsv": stuckHeader + "\n" +
			"10:00:05\t21\tPOST\t/index.php\t10.2\tS\tsk_wait_data\t45\t800\n" +
			"10:00:10\t21\tPOST\t/index.php\t15.2\tS\tsk_wait_data\t45\t810\n" +
			"10:00:05\t22\tPOST\t/index.php\t10.0\tS\tsk_wait_data\t45\t500\n" +
			"10:00:10\t22\tPOST\t/index.php\t15.0\tS\tsk_wait_data\t45\t505\n" +
			"10:00:10\t23\tGET\t/index.php\t11.0\tR\t0\trunning\t9000\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	r, err := l.GenerateReport(e, 1)
	if err != nil {
		t.Fatal(err)
	}
	n := r.Scenarios[0].Levels[0]
	if w := n.DBWaits; w == nil || w.Samples != 3 || w.Lock != 2 || w.IdleInTx != 1 || len(w.Log) != 1 || w.Log[0].Name != "still waiting for ShareLock" ||
		w.Queries[0].Name != `update ? set ? = $? where ? = ?` || w.Queries[0].N != 2 {
		t.Fatalf("esperas do banco: %+v", w)
	}
	if s := n.Stuck; s == nil || s.Processes != 3 || s.WithoutCPU != 2 || s.MaxSec != 15.2 || s.States[0].Name != "esperando rede ou arquivo (recvfrom)" {
		t.Fatalf("processos presos: %+v", n.Stuck)
	}
	if f := findingWith(r, "Sessões do banco esperando"); f == nil || !strings.Contains(f.Detail, "2 amostras esperando lock") ||
		!strings.Contains(f.Detail, `log do banco: "still waiting for ShareLock" 1 vez`) {
		t.Fatalf("achado do banco: %+v", f)
	}
	if f := findingWith(r, "Processos PHP parados sem usar CPU"); f == nil || !strings.Contains(f.Detail, "2 processos de 3 presos") {
		t.Fatalf("achado dos processos presos: %+v", f)
	}
}

// A flow that logs in on every iteration is pointed out; one that logs in once per
// virtual user and reuses the session is not.
func TestSessionReuseByFlow(t *testing.T) {
	l := testLab(t)
	e, dir := writeRun(t, l, "20261116-110000-portal", []int{42})
	point := func(metric, name, scenario string) string {
		tags := fmt.Sprintf(`"scenario":%q`, scenario)
		if name != "" {
			tags += fmt.Sprintf(`,"name":%q,"status":"200","expected_response":"true"`, name)
		}
		return fmt.Sprintf(`{"metric":%q,"type":"Point","data":{"time":"t","value":1,"tags":{%s}}}`, metric, tags)
	}
	var lines []string
	for range 10 {
		lines = append(lines, point("http_req_duration", "POST /auth/login", "cidadao"), point("iterations", "", "cidadao"))
		lines = append(lines, point("http_req_duration", "GET /minha-conta", "fila"), point("iterations", "", "fila"))
	}
	lines = append(lines, point("http_req_duration", "POST /auth/login", "fila"), point("http_req_duration", "POST /auth/logout", "cidadao"))
	writeCollection(t, dir, "misto-42vus", lines...)
	r, err := l.GenerateReport(e, 1)
	if err != nil {
		t.Fatal(err)
	}
	got := fmt.Sprint(r.Scenarios[0].Levels[0].Sessions)
	if got != "[{cidadao 10 10 1} {fila 10 1 0}]" {
		t.Fatalf("sessões por fluxo: %s", got)
	}
	f := findingWith(r, "faz login a cada iteração")
	if f == nil || !strings.Contains(f.Title, "cidadao") || strings.Contains(f.Title, "fila") {
		t.Fatalf("achado de login por iteração: %+v", f)
	}
}

// A variant of montagem.json is applied as a whole over the test: explicit false values
// win over what the form (or an earlier run) carried, and an unknown variant is refused.
func TestVariantOverridesInheritedParts(t *testing.T) {
	setup := []byte(`{"cenarios":["login"],"variantes":{
		"homolog":{"descricao":"Suposição: Apache prefork com KeepAlive, 0,5 CPU e 500M","cpu_app":"0.5","mem_app":"500m","sem_keepalive":false,"sem_jit":false},
		"Inválida":{"cpu_app":"1"}}}`)
	variants, warnings := parseVariants(setup)
	if len(variants) != 1 || variants[0].Name != "homolog" || len(warnings) != 1 || !strings.Contains(warnings[0], `"Inválida"`) {
		t.Fatalf("variantes: %+v %v", variants, warnings)
	}
	u := &Upload{DB: "pgsql", Detection: Detection{Scenarios: []string{"login"}, SuggestedPHP: "8.5", DockerPort: 80, Variants: variants}}
	inherited := DefaultParams(u)
	inherited.NoKeepAlive, inherited.NoJIT, inherited.AppCPU = true, true, "1"
	inherited.Variables = map[string]string{"DB_PERSISTENT": "true"}

	p := inherited.clone()
	p.Variant = "homolog"
	if err := ApplyVariant(u, &p); err != nil {
		t.Fatal(err)
	}
	if p.NoKeepAlive || p.NoJIT || p.AppCPU != "0.5" || p.AppMem != "500m" || p.VariantNote != "Suposição: Apache prefork com KeepAlive, 0,5 CPU e 500M" {
		t.Fatalf("variante não prevaleceu: %+v", p)
	}
	if p.Variables["DB_PERSISTENT"] != "true" || !inherited.NoKeepAlive {
		t.Fatalf("o que a variante não fixa fica, e a base não muda: %+v / %+v", p, inherited)
	}
	if got := VariantParams(u, inherited)["homolog"]; got.AppCPU != "0.5" || inherited.AppCPU != "1" {
		t.Fatalf("parâmetros resolvidos da variante: %+v", got)
	}
	missing := inherited.clone()
	missing.Variant = "producao"
	if err := ApplyVariant(u, &missing); err == nil || !strings.Contains(err.Error(), `"producao" não existe`) {
		t.Fatalf("variante ausente: %v", err)
	}
	if len(PartDifferences(inherited, p)) < 2 {
		t.Fatal("a comparação deve avisar da variante e dos recursos")
	}
}

// Repeat until it reproduces: the series stops at the attempt whose report shows the
// condition, queues the next attempt with the same parameters otherwise, and stops at
// the limit or when an attempt fails.
func TestRepeatSeriesStopsWhenConditionShowsUp(t *testing.T) {
	l := testLab(t)
	if _, err := l.DB.DB.Exec(`INSERT INTO usuarios(id,login,nome,senha_hash,papel,criado_em,atualizado_em) VALUES(7,'bruno','Bruno Costa','hash','dev','2026','2026')`); err != nil {
		t.Fatal(err)
	}
	u := &Upload{ID: "20261116-120000-carteira", Project: "carteira", DB: "pgsql",
		Detection: Detection{Scenarios: []string{"login"}, SuggestedPHP: "8.5", DockerPort: 80}}
	if err := os.MkdirAll(l.UploadDir(u.ID), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := l.SaveUpload(u); err != nil {
		t.Fatal(err)
	}
	par := DefaultParams(u)
	par.Levels, par.Targets.MaxMs = []int{84}, 10000
	rule := StopRule{MaxMs: 30000, Fatal: true}
	attempt := func(n int, maxMs float64, fatal bool) (*Run, *strings.Builder) {
		t.Helper()
		e, err := l.NewRun(u, par, "Bruno Costa", 7)
		if err != nil {
			t.Fatal(err)
		}
		e.Repeat = &RepeatSeries{First: "primeira", Attempt: n, Max: 3, Until: rule}
		e.Status = StatusDone
		dir := l.RunDir(e.ID)
		writeCollection(t, dir, "login-84vus", request("POST /auth/login", maxMs, true, ""))
		if fatal {
			os.WriteFile(filepath.Join(dir, "login-84vus-app.log"), []byte("app-1  | NOTICE: PHP message: PHP Fatal error:  Allowed memory size of 268435456 bytes exhausted (tried to allocate 20480 bytes) in /var/www/html/app/X.php on line 1\n"), 0o644)
		}
		if _, err := l.GenerateReport(e, 1); err != nil {
			t.Fatal(err)
		}
		if err := l.Save(e); err != nil {
			t.Fatal(err)
		}
		var log strings.Builder
		l.continueSeries(e, &log)
		return e, &log
	}

	_, log := attempt(1, 12000, false)
	if !strings.Contains(log.String(), "tentativa 2 de 3 na fila") || len(l.queue) != 1 {
		t.Fatalf("sem a condição deve enfileirar a próxima: %q fila=%v", log, l.queue)
	}
	next, err := l.LoadRun(l.queue[0])
	if err != nil || next.Repeat == nil || next.Repeat.Attempt != 2 || next.Repeat.First != "primeira" || next.Requester != "Bruno Costa" || next.UserID != 7 {
		t.Fatalf("próxima tentativa: %+v %v", next, err)
	}

	e, log := attempt(2, 12000, true)
	if !strings.Contains(log.String(), "condição atingida na tentativa 2 de 3") || len(l.queue) != 1 {
		t.Fatalf("com erro fatal a série termina: %q fila=%v", log, l.queue)
	}
	saved, _ := l.LoadRun(e.ID)
	if !saved.Repeat.Reproduced || !strings.Contains(saved.Repeat.Reason, "Allowed memory size") {
		t.Fatalf("o motivo fica na execução: %+v", saved.Repeat)
	}

	if _, log = attempt(3, 12000, false); !strings.Contains(log.String(), "não apareceu em 3 tentativas") || len(l.queue) != 1 {
		t.Fatalf("no limite a série termina: %q", log)
	}

	failed, _ := attempt(1, 12000, false)
	l.queue = nil
	failed.Status = StatusFailed
	log = &strings.Builder{}
	l.continueSeries(failed, log)
	if !strings.Contains(log.String(), "terminou como falhou") || len(l.queue) != 0 {
		t.Fatalf("tentativa que falhou encerra a série: %q", log)
	}
}

func TestPHPFatalRejectsOtherwiseHealthyCapacity(t *testing.T) {
	l := testLab(t)
	e, dir := writeRun(t, l, "20261116-150000-fatal", []int{1})
	writeCollection(t, dir, "misto-1vus", request("GET /home", 100, true, ""))
	if err := os.WriteFile(filepath.Join(dir, "misto-1vus-app.log"), []byte("PHP Fatal error: Allowed memory size of 268435456 bytes exhausted in /var/www/html/app/Worker.php on line 42\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r, err := l.GenerateReport(e, 1)
	if err != nil {
		t.Fatal(err)
	}
	if r.Scenarios[0].Capacity != 0 || r.Scenarios[0].Levels[0].Status != LevelCritical ||
		r.Verdict.Level != LevelCritical || !strings.Contains(r.Verdict.Summary, "erro fatal do PHP") {
		t.Fatalf("um worker com erro fatal não pode certificar a capacidade: %+v", r)
	}
}

func TestHomologAssumptionResetsPreviousEnvironment(t *testing.T) {
	u := &Upload{DB: "pgsql", Detection: Detection{Dockerfile: true, SuggestedPHP: "8.4", DockerPort: 80, Scenarios: []string{"login"}}}
	u.Detection.homologAssumption()
	p := DefaultParams(u)
	p.Environment, p.AppCPU, p.AppMem = EnvDefault, "4", "4g"
	p.NoKeepAlive, p.NoJIT = true, true
	p.DBSettings, p.PHPIni = []string{"jit=off"}, []string{"memory_limit=9G"}
	p.Levels, p.Targets.MaxMs, p.Variant = []int{84}, 10000, "homolog-suposicao"
	if err := ApplyVariant(u, &p); err != nil {
		t.Fatal(err)
	}
	if p.Environment != EnvDockerfile || p.AppCPU != "0.5" || p.AppMem != "500m" ||
		p.NoKeepAlive || p.NoJIT || len(p.DBSettings) != 0 || len(p.PHPIni) != 0 || p.Levels[0] != 84 || p.Targets.MaxMs != 10000 {
		t.Fatalf("hipótese deve isolar ambiente, preservando carga/metas: %+v", p)
	}
	variants, warnings := parseVariants([]byte(`{"variantes":{"invalida":{"niveis":[999]},"valida":{"sem_jit":false}}}`))
	if len(variants) != 1 || variants[0].Name != "valida" || len(warnings) != 1 {
		t.Fatalf("variante não pode mudar carga silenciosamente: %+v %v", variants, warnings)
	}
}

func TestRepeatConditionIncludesRampAndDrain(t *testing.T) {
	rep := &Report{Profile: ProfileArrivals, Scenarios: []*ScenarioReport{{Name: "chegadas", Levels: []*LevelReport{{VUs: 42, Max: 100, FullMax: 55000}}}}}
	if ok, reason := (StopRule{MaxMs: 30000}).Met(rep); !ok || !strings.Contains(reason, "42 pessoas/min") {
		t.Fatalf("a reprodução não pode perder incidente fora do regime: %v %q", ok, reason)
	}
	if ok, _ := (StopRule{MaxMs: 60000}).Met(rep); ok {
		t.Fatal("tempo abaixo do limite não pode encerrar a série")
	}
}

func TestRoundDiagnosisKeepsFatalOutsideBoundedLog(t *testing.T) {
	stream := strings.Repeat("app-1 | warning: before\n", appLogHead+10) +
		"app-1 | PHP Fatal error: Allowed memory size of 268435456 bytes exhausted in app/Loop.php on line 12\n" +
		strings.Repeat("app-1 | warning: after\n", appLogTail+10)
	c, _ := fakeDBDocker(t, "pgsql", map[string]string{"logs": stream})
	c.startCollection("misto-84vus")
	c.saveRoundLog(context.Background(), "misto-84vus")
	raw, err := os.ReadFile(filepath.Join(c.outDir, "misto-84vus-app.log"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "PHP Fatal") {
		t.Fatal("a fixture precisa exercitar a parte omitida do texto")
	}
	php := readPHPLog(filepath.Join(c.outDir, "misto-84vus-app.log"))
	if php == nil || len(php.Fatal) != 1 || php.Fatal[0].N != 1 {
		t.Fatalf("o diagnóstico perdeu o fatal no meio omitido do log: %+v", php)
	}
}
