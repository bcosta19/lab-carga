package lab

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Lines of the current provider: cpu_ms (user + system CPU of the PHP process in the request)
// and duracao_ms (wall time inside PHP). The slowest route is the one that waits (database),
// not the one that burns CPU.
func TestAggregateAppRoutesWithCPUAndDuration(t *testing.T) {
	lines := strings.Join([]string{
		`{"rota":"GET /carteiras/{carteira}/pdf","status":200,"consultas":10,"consultas_ms":900,"memoria":1000,"cpu_ms":40,"duracao_ms":1200}`,
		`{"rota":"GET /carteiras/{carteira}/pdf","status":200,"consultas":30,"consultas_ms":700,"memoria":2000,"cpu_ms":60,"duracao_ms":800}`,
		`{"rota":"GET /painel","status":200,"consultas":2,"consultas_ms":4,"memoria":500,"cpu_ms":250.5,"duracao_ms":300}`,
		`{"rota":"GET /painel","status":200,"consultas":2,"consultas_ms":4,"memoria":500,"cpu_ms":349.5,"duracao_ms":500}`,
		`{"rota":"POST /auth/login","status":302,"consultas":1,"consultas_ms":1,"memoria":100,"cpu_ms":0,"duracao_ms":2}`,
		`linha inválida`,
	}, "\n")
	routes, err := aggregateAppRoutes(strings.NewReader(lines))
	if err != nil {
		t.Fatal(err)
	}
	if len(routes) != 3 {
		t.Fatalf("rotas: %+v", routes)
	}
	// Heaviest CPU consumers first, not the most queries (the pdf has 20 queries per request).
	if routes[0].Route != "GET /painel" || routes[1].Route != "GET /carteiras/{carteira}/pdf" || routes[2].Route != "POST /auth/login" {
		t.Fatalf("ordem por CPU: %+v", routes)
	}
	painel, pdf := routes[0], routes[1]
	if painel.CPUMsAvg != 300 || painel.CPUMsMax != 349.5 || painel.CPUSecTotal != 0.6 || painel.DurationMsAvg != 400 {
		t.Errorf("painel: %+v", painel)
	}
	if pdf.CPUMsAvg != 50 || pdf.CPUMsMax != 60 || pdf.CPUSecTotal != 0.1 || pdf.DurationMsAvg != 1000 {
		t.Errorf("pdf: %+v", pdf)
	}
	// The existing fields do not change.
	if pdf.Requests != 2 || pdf.QueriesAvg != 20 || pdf.QueriesMax != 30 || pdf.QueryMsAvg != 800 || pdf.MemAvg != 1500 || pdf.MemMax != 2000 {
		t.Errorf("campos de antes: %+v", pdf)
	}
}

// Providers installed before cpu_ms and duracao_ms existed: same result as always, ordered by
// total queries, and the JSON has no CPU keys (the panel shows no CPU columns).
func TestAggregateAppRoutesWithoutCPUFieldsKeepsOrderAndJSON(t *testing.T) {
	lines := strings.Join([]string{
		`{"rota":"GET /a","status":200,"consultas":4,"consultas_ms":1,"memoria":10}`,
		`{"rota":"GET /b","status":200,"consultas":50,"consultas_ms":9,"memoria":20}`,
		`{"rota":"GET /a","status":200,"consultas":6,"consultas_ms":3,"memoria":30}`,
	}, "\n")
	routes, err := aggregateAppRoutes(strings.NewReader(lines))
	if err != nil {
		t.Fatal(err)
	}
	if len(routes) != 2 || routes[0].Route != "GET /b" || routes[1].Route != "GET /a" {
		t.Fatalf("ordem por consultas: %+v", routes)
	}
	b, _ := json.Marshal(routes)
	for _, key := range []string{"cpu_ms_med", "cpu_ms_max", "cpu_s_total", "duracao_ms_med"} {
		if strings.Contains(string(b), key) {
			t.Errorf("JSON de provider antigo tem %s: %s", key, b)
		}
	}
	// An old report on disk (without the keys) still reads.
	file := filepath.Join(t.TempDir(), "x-rotas-app.json")
	os.WriteFile(file, []byte(`[{"rota":"GET /a","req":2,"consultas_med":5,"consultas_max":6,"consultas_ms_med":2,"memoria_med":20,"memoria_max":30}]`), 0o644)
	if got := readAppRoutes(file); len(got) != 1 || got[0].CPUSecTotal != 0 || got[0].DurationMsAvg != 0 || got[0].Requests != 2 {
		t.Errorf("rotas lidas: %+v", got)
	}
}

// Lines with and without the new fields in the same round (provider updated while the
// measurement ran): the average only counts the lines that reported.
func TestAggregateAppRoutesMixedLines(t *testing.T) {
	lines := strings.Join([]string{
		`{"rota":"GET /a","status":200,"consultas":1,"consultas_ms":1,"memoria":10}`,
		`{"rota":"GET /a","status":200,"consultas":1,"consultas_ms":1,"memoria":10,"cpu_ms":80,"duracao_ms":100}`,
		`{"rota":"GET /b","status":200,"consultas":9,"consultas_ms":1,"memoria":10}`,
	}, "\n")
	routes, err := aggregateAppRoutes(strings.NewReader(lines))
	if err != nil {
		t.Fatal(err)
	}
	if routes[0].Route != "GET /a" || routes[0].CPUMsAvg != 80 || routes[0].DurationMsAvg != 100 || routes[1].CPUSecTotal != 0 {
		t.Errorf("linhas mistas: %+v", routes)
	}
}

// With the routes ordered by CPU, the N+1 finding still names the route with the most queries.
func TestQueriesFindingNamesRouteWithMostQueriesWhenOrderedByCPU(t *testing.T) {
	l := testLab(t)
	e := &Run{ID: "20261115-003128-carteira", Params: Params{Scenarios: []string{"misto"}, Levels: []int{42}, Duration: "30s", Targets: defaultTargets}}
	dir := l.RunDir(e.ID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := l.Save(e); err != nil {
		t.Fatal(err)
	}
	routes := []AppRoute{
		{Route: "GET /painel", Requests: 100, QueriesAvg: 2, QueriesMax: 3, CPUMsAvg: 300, CPUSecTotal: 30},
		{Route: "GET /carteiras/{carteira}/pdf", Requests: 10, QueriesAvg: 200, QueriesMax: 220, CPUMsAvg: 50, CPUSecTotal: 0.5},
	}
	b, _ := json.Marshal(routes)
	files := map[string]string{
		"misto-42vus-rotas-app.json": string(b),
		"misto-42vus-queries.tsv":    "# total=107\ntotal_s\texecucoes\tmedia_ms\tlinhas_por_exec\tconsulta\n0.1\t107\t1\t1\tselect 1\n",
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
	if got := r.Scenarios[0].Levels[0].AppRoutes; len(got) != 2 || got[0].Route != "GET /painel" {
		t.Fatalf("rotas do relatório: %+v", got)
	}
	var detail string
	for _, f := range r.Findings {
		if strings.Contains(f.Title, "Muitas queries por requisição") {
			detail = f.Detail
		}
	}
	if !strings.Contains(detail, "A rota que mais soma consultas é GET /carteiras/{carteira}/pdf: 200 por requisição") {
		t.Fatalf("achado de consultas: %q", detail)
	}
}
