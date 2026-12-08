package lab

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeDBDocker answers like docker compose for the database and the application:
// each file in outputs is printed when the command contains its key.
func fakeDBDocker(t *testing.T, db string, outputs map[string]string) (*runRunner, func() string) {
	t.Helper()
	dir := t.TempDir()
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$LAB_TEST_COMANDOS\"\ncase \"$*\" in\n" +
		"  *recusada*EXPLAIN*) echo 'ERROR:  permission denied for table recusada' >&2; exit 1 ;;\n"
	i := 0
	for key, out := range outputs {
		file := filepath.Join(dir, "saida"+string(rune('a'+i)))
		i++
		if err := os.WriteFile(file, []byte(out), 0o644); err != nil {
			t.Fatal(err)
		}
		script += "  *'" + key + "'*) cat '" + file + "' ;;\n"
	}
	script += "esac\n"
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	logFile := filepath.Join(dir, "comandos.log")
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("LAB_TEST_COMANDOS", logFile)
	c := &runRunner{upload: &Upload{DB: db}, workDir: dir, outDir: dir, log: io.Discard,
		measureStart: time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC)}
	return c, func() string {
		b, _ := os.ReadFile(logFile)
		return string(b)
	}
}

// PostgreSQL log as the server writes it during a round: continuation lines with a
// tab, parameters in DETAIL, bind lines (ignored) and a simple-protocol statement.
const pgRoundLog = `2026-11-14 10:00:00.100 UTC [80] LOG:  duration: 0.300 ms  execute pdo_stmt_00000001: select * from "carteiras" where "id" = $1 and "status" <> $2
2026-11-14 10:00:00.101 UTC [80] DETAIL:  Parameters: $1 = '5', $2 = 'a,b''c'
2026-11-14 10:00:00.200 UTC [81] LOG:  duration: 150.000 ms  execute pdo_stmt_00000002: select *
	  from "carteiras" where "id" = $1 and "status" <> $2
2026-11-14 10:00:00.201 UTC [81] DETAIL:  Parameters: $1 = '42', $2 = 'it''s'
2026-11-14 10:00:00.300 UTC [82] LOG:  duration: 1.000 ms  execute <unnamed>: select * from "recusada" where "id" = $1
2026-11-14 10:00:00.301 UTC [82] DETAIL:  Parameters: $1 = '7'
2026-11-14 10:00:00.400 UTC [83] LOG:  duration: 120.000 ms  statement: select count(*) from "pedidos" where "status" = 'pago'
2026-11-14 10:00:00.500 UTC [84] LOG:  duration: 0.100 ms  bind pdo_stmt_00000009: select * from "sem_exemplo" where "id" = $1
2026-11-14 10:00:00.501 UTC [84] DETAIL:  Parameters: $1 = '1'
2026-11-14 10:00:00.600 UTC [85] LOG:  duration: 130.000 ms  execute pdo_stmt_0000000a: select * from "contas" where "id" = $1 for update
2026-11-14 10:00:00.601 UTC [85] DETAIL:  Parameters: $1 = '3'
2026-11-14 10:00:00.700 UTC [86] LOG:  duration: 140.000 ms  execute pdo_stmt_0000000b: select lo_export("arquivo", $1)
2026-11-14 10:00:00.701 UTC [86] DETAIL:  Parameters: $1 = '/tmp/x'
`

func TestPostgresPlansUseSlowestRecordedExecution(t *testing.T) {
	pgss := strings.Join([]string{
		"2.5000\t1000\t1000\tselect * from \"carteiras\" where \"id\" = $1 and \"status\" <> $2",
		"1.0000\t10\t10\tselect * from \"contas\" where \"id\" = $1 for update",
		"0.9000\t5\t5\tupdate \"contas\" set \"saldo\" = $1",
		"0.5000\t100\t100\tselect * from \"recusada\" where \"id\" = $1",
		"0.4000\t100\t100\tselect * from \"sem_exemplo\" where \"id\" = $1",
		"0.3500\t3\t3\tselect lo_export(\"arquivo\", $1)",
		"0.3000\t20\t20\tselect count(*) from \"pedidos\" where \"status\" = $1",
	}, "\n")
	c, commands := fakeDBDocker(t, "pgsql", map[string]string{
		"logs --no-color":    pgRoundLog,
		"FROM pg_stat_state": pgss,
		"EXPLAIN":            "Index Scan using carteiras_pkey on carteiras\n  Index Cond: (id = 42)\nExecution Time: 0.040 ms\n",
	})
	queries := c.collectQueries(context.Background(), filepath.Join(c.outDir, "x-10vus-queries.tsv"))
	c.explainQueries(context.Background(), queries, filepath.Join(c.outDir, "x-10vus-planos.json"))

	plans := readPlans(filepath.Join(c.outDir, "x-10vus-planos.json"))
	if len(plans) != 3 {
		t.Fatalf("esperados 3 planos (carteiras, recusada, pedidos): %+v", plans)
	}
	if !strings.Contains(plans[0].Query, `"carteiras"`) || !strings.Contains(plans[0].Plan, "Index Cond: (id = 42)") {
		t.Fatalf("plano da consulta mais pesada: %+v", plans[0])
	}
	if !strings.Contains(plans[1].Query, `"recusada"`) || plans[1].Plan != "" || !strings.Contains(plans[1].Error, "permission denied") {
		t.Fatalf("falha do EXPLAIN deve aparecer como erro: %+v", plans[1])
	}
	if !strings.Contains(plans[2].Query, `"pedidos"`) || plans[2].Plan == "" {
		t.Fatalf("consulta sem parâmetros: %+v", plans[2])
	}

	log := commands()
	reset := strings.Index(log, "ALTER SYSTEM RESET log_min_duration_statement")
	if reset < strings.Index(log, "logs --no-color") || reset > strings.Index(log, "EXPLAIN") {
		t.Fatalf("o log extra do PostgreSQL deve ser desligado depois da leitura e antes dos planos:\n%s", log)
	}
	for _, want := range []string{
		"logs --no-color --no-log-prefix --since 2026-11-14T09:59:59Z db",
		"-c BEGIN READ ONLY -c SET LOCAL statement_timeout = '30s' -c PREPARE lab_plano AS select *\n  from \"carteiras\"",
		"-c EXPLAIN (ANALYZE, BUFFERS) EXECUTE lab_plano('42', 'it''s') -c ROLLBACK",
		"-c EXPLAIN (ANALYZE, BUFFERS) select count(*) from \"pedidos\" where \"status\" = 'pago'",
	} {
		if !strings.Contains(log, want) {
			t.Fatalf("comando ausente: %q\n%s", want, log)
		}
	}
	for _, never := range []string{"for update -c", "update \"contas\" set", "sem_exemplo\" where \"id\" = $1 -c", "lo_export(\"arquivo\", $1) -c"} {
		if strings.Contains(log, never) {
			t.Fatalf("não deveria executar de novo %q:\n%s", never, log)
		}
	}
}

func TestMySQLPlanUsesSlowLogExample(t *testing.T) {
	slow := "0.002000\t1\tselect * from carteiras where id = 5\n" +
		"0.900000\t30000\tselect *\\nfrom carteiras where id = 42\n" +
		"0.500000\t1\tupdate contas set saldo = 1 where id = 3\n"
	c, commands := fakeDBDocker(t, "mysql", map[string]string{
		"mysql.slow_log": slow,
		// As the client prints it in batch mode: newlines escaped, including the last one.
		"EXPLAIN ANALYZE": "-> Filter: (carteiras.id = 42)\\n    -> Table scan on carteiras  (actual time=0.1..80 rows=30000 loops=1)\\n\n",
	})
	queries := c.collectQueries(context.Background(), filepath.Join(c.outDir, "x-10vus-queries.tsv"))
	c.explainQueries(context.Background(), queries, filepath.Join(c.outDir, "x-10vus-planos.json"))

	plans := readPlans(filepath.Join(c.outDir, "x-10vus-planos.json"))
	if len(plans) != 1 || plans[0].Query != "select * from carteiras where id = ?" ||
		plans[0].Plan != "-> Filter: (carteiras.id = 42)\n    -> Table scan on carteiras  (actual time=0.1..80 rows=30000 loops=1)" {
		t.Fatalf("plano: %+v", plans)
	}
	log := commands()
	if !strings.Contains(log, "-N -B app -e SET SESSION TRANSACTION READ ONLY; SET SESSION max_execution_time = 30000; EXPLAIN ANALYZE select *\nfrom carteiras where id = 42") {
		t.Fatalf("EXPLAIN deve usar a execução mais lenta, só leitura:\n%s", log)
	}
	if strings.Contains(log, "EXPLAIN ANALYZE update") {
		t.Fatalf("escrita não pode ser executada de novo:\n%s", log)
	}
}

func TestParsePGParameters(t *testing.T) {
	got, ok := parsePGParameters(`$1 = 'a, b', $2 = NULL, $3 = 'x''y'`)
	if !ok || strings.Join(got, "|") != `'a, b'|NULL|'x''y'` {
		t.Fatalf("%v %q", ok, got)
	}
	for _, bad := range []string{`$2 = '1'`, `$1 = 'aberto`, `$1 = 5`} {
		if _, ok := parsePGParameters(bad); ok {
			t.Fatalf("aceitou %q", bad)
		}
	}
}

// Round where the application had the provider installed: the report names the route
// behind the queries per request and the PHP-FPM memory explains the app container peak.
func TestReportNamesRouteAndFPMMemory(t *testing.T) {
	routes := strings.Join([]string{
		`{"rota":"GET /carteiras/{carteira}/pdf","status":200,"consultas":180,"consultas_ms":40.5,"memoria":94371840}`,
		`{"rota":"GET /carteiras/{carteira}/pdf","status":200,"consultas":220,"consultas_ms":59.5,"memoria":104857600}`,
		`{"rota":"POST /auth/login","status":302,"consultas":4,"consultas_ms":1,"memoria":8388608}`,
		`linha inválida`,
		`{"rota":"POST /auth/login","status":302,"consultas":6,"consultas_ms":3,"memoria":8388608}`,
	}, "\n")
	c, commands := fakeDBDocker(t, "pgsql", map[string]string{"lab-carga-rotas": routes})
	c.collectAppRoutes(context.Background(), filepath.Join(c.outDir, "misto-42vus-rotas-app.json"))
	if !strings.Contains(commands(), "exec -T app sh -c cat /tmp/lab-carga-rotas.jsonl 2>/dev/null; rm -f /tmp/lab-carga-rotas.jsonl") {
		t.Fatalf("arquivo da aplicação deve ser lido e removido:\n%s", commands())
	}

	l := testLab(t)
	e := &Run{ID: "20261114-100000-carteira", Params: Params{Scenarios: []string{"misto"}, Levels: []int{42}, Duration: "30s", Targets: defaultTargets},
		Limits: map[string][2]float64{"app": {100, 1 << 30}}}
	dir := l.RunDir(e.ID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := l.Save(e); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(c.outDir, "misto-42vus-rotas-app.json"))
	files := map[string]string{
		"misto-42vus-rotas-app.json": string(b),
		"misto-42vus-queries.tsv":    "# total=107\ntotal_s\texecucoes\tmedia_ms\tlinhas_por_exec\tconsulta\n0.1\t107\t1\t1\tselect 1\n",
		"misto-42vus-stats.csv":      "timestamp,servico,cpu_perc,mem_usage\n1,app,90,1023MiB\n",
		"misto-42vus-fpm.jsonl": `{"active processes":16,"listen queue":3,"max children reached":0,"processes":[{"pid":7,"state":"Idle","last request memory":104857600},{"pid":8,"state":"Running","last request memory":0},{"pid":9,"state":"Idle","last request memory":8388608}]}` + "\n" +
			`{"active processes":16,"listen queue":0,"max children reached":2}` + "\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	validCollection(t, dir, "misto-42vus")
	r, err := l.GenerateReport(e, 1)
	if err != nil {
		t.Fatal(err)
	}
	n := r.Scenarios[0].Levels[0]
	if len(n.AppRoutes) != 2 || n.AppRoutes[0].Route != "GET /carteiras/{carteira}/pdf" || n.AppRoutes[0].Requests != 2 ||
		n.AppRoutes[0].QueriesAvg != 200 || n.AppRoutes[0].QueriesMax != 220 || n.AppRoutes[0].QueryMsAvg != 50 || n.AppRoutes[0].MemMax != 104857600 {
		t.Fatalf("rotas da aplicação: %+v", n.AppRoutes)
	}
	if n.FPM == nil || n.FPM.ReqMemMax != 104857600 || n.FPM.MemSumMax != 113246208 || n.FPM.Exhausted != 2 {
		t.Fatalf("memória do PHP-FPM: %+v", n.FPM)
	}
	var queries, memory string
	for _, f := range r.Findings {
		if strings.Contains(f.Title, "Muitas queries por requisição") {
			queries = f.Detail
		}
		if strings.Contains(f.Title, "Memória do") {
			memory = f.Detail
		}
	}
	if !strings.Contains(queries, "A rota que mais soma consultas é GET /carteiras/{carteira}/pdf: 200 por requisição em média, até 220.") {
		t.Fatalf("achado de consultas sem a rota: %q", queries)
	}
	if !strings.Contains(memory, "a maior requisição usou 100 MB e a soma estimada dos") || !strings.Contains(memory, "chegou a 108 MB") {
		t.Fatalf("achado de memória sem o PHP-FPM: %q", memory)
	}
}

// Without the provider in the project the application writes nothing: no file, and
// the report keeps the round-wide numbers as before.
func TestAppRoutesAbsentWithoutProvider(t *testing.T) {
	c, _ := fakeDBDocker(t, "pgsql", map[string]string{})
	file := filepath.Join(c.outDir, "x-10vus-rotas-app.json")
	c.collectAppRoutes(context.Background(), file)
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("não deveria gravar rotas sem dados: %v", err)
	}
	if readAppRoutes(file) != nil {
		t.Fatal("rotas inventadas")
	}
}

// Real run (20261115-003128-portal-exemplo): the app container averaged 63% of its core
// but peaked at 104%, with 16/16 PHP-FPM processes busy and 31 requests queued. The average
// included the idle ramp-up and drain, and the report said "A CPU tem folga".
func TestFPMExhaustedDoesNotClaimCPUSlackAtPeak(t *testing.T) {
	stats := func(cpu ...string) string {
		var b strings.Builder
		b.WriteString("timestamp,servico,cpu_perc,mem_usage\n")
		for i, v := range cpu {
			fmt.Fprintf(&b, "%d,app,%s,300MiB\n", i, v)
		}
		return b.String()
	}
	for _, tc := range []struct {
		name, stats   string
		want, notWant string
	}{
		// average ~59%, peak 104.3%.
		{"pico no limite com média baixa", stats("104.3", "104.3", "104.3", "104.3", "104.3", "104.3", "30", "20", "10", "10", "5", "2"),
			"chegou a 104% no pico", "tem folga"},
		{"média no limite", stats("90", "95", "100", "80"), "também está no limite", "tem folga"},
		{"folga", stats("30", "40", "50", "35"), "A CPU tem folga (média de 39% e pico de 50% do limite)", "no limite"},
		{"sem medição", "", "Sem a medição de CPU", "tem folga"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := testLab(t)
			e := &Run{ID: "20261115-003128-carteira", Params: Params{Scenarios: []string{"misto"}, Levels: []int{42}, Duration: "30s", Targets: defaultTargets},
				Limits: map[string][2]float64{"app": {100, 1 << 30}}}
			dir := l.RunDir(e.ID)
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := l.Save(e); err != nil {
				t.Fatal(err)
			}
			files := map[string]string{
				"misto-42vus-fpm.jsonl": `{"active processes":16,"listen queue":31,"max children reached":1}` + "\n",
			}
			if tc.stats != "" {
				files["misto-42vus-stats.csv"] = tc.stats
			}
			for name, content := range files {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			validCollection(t, dir, "misto-42vus")
			r, err := l.GenerateReport(e, 1)
			if err != nil {
				t.Fatal(err)
			}
			var suggestion string
			for _, f := range r.Findings {
				if strings.Contains(f.Title, "Processos PHP-FPM esgotados") {
					suggestion = f.Suggestion
				}
			}
			if suggestion == "" {
				t.Fatalf("sem o achado de PHP-FPM esgotado: %+v", r.Findings)
			}
			if !strings.Contains(suggestion, tc.want) || strings.Contains(suggestion, tc.notWant) {
				t.Errorf("sugestão = %q\nquer %q e não quer %q", suggestion, tc.want, tc.notWant)
			}
		})
	}
}
