package lab

import (
	"compress/gzip"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeCollection writes a k6 JSON output with the given lines.
func writeCollection(t *testing.T, dir, base string, lines ...string) {
	t.Helper()
	f, err := os.Create(filepath.Join(dir, base+".json.gz"))
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	for _, l := range lines {
		fmt.Fprintln(gz, l)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()
}

func request(name string, ms float64, ok bool, phase string) string {
	tags := fmt.Sprintf(`"name":%q,"status":"200","expected_response":"%v"`, name, ok)
	if phase != "" {
		tags += fmt.Sprintf(`,"fase":%q`, phase)
	}
	return fmt.Sprintf(`{"metric":"http_req_duration","type":"Point","data":{"time":"t","value":%v,"tags":{%s}}}`, ms, tags)
}

func droppedPoint(scenario string) string {
	return fmt.Sprintf(`{"metric":"dropped_iterations","type":"Point","data":{"time":"t","value":1,"tags":{"scenario":%q}}}`, scenario)
}

func readWrapper(t *testing.T, c *runRunner, l k6Load, summary string) (string, string) {
	t.Helper()
	name, err := c.wrapper(l, summary)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(c.scenDir, name))
	if err != nil {
		t.Fatal(err)
	}
	return name, string(b)
}

func TestArrivalsWrapperNormal(t *testing.T) {
	c := &runRunner{scenDir: t.TempDir(), p: Params{Scenarios: []string{"navegar", "inscrever"}, Weights: map[string]int{"navegar": 3},
		Duration: "2m", Ramp: 30, Profile: ProfileArrivals}}
	load := c.roundLoad(ArrivalsScenario, 200)
	if load.VUs[0]+load.VUs[1] != 200 || load.VUs[0] != 150 || load.Situation != SituationNormal || !load.Arrivals {
		t.Fatalf("carga = %+v", load)
	}
	name, js := readWrapper(t, c, load, "chegadas-200pm-resumo.json")
	if name != "_lab_chegadas_200.js" {
		t.Errorf("nome = %q", name)
	}
	for _, want := range []string{
		`"navegar": { exec: 'lab_0_navegar', executor: 'ramping-arrival-rate', timeUnit: '1m', startRate: 0, preAllocatedVUs: 75, maxVUs: 750, stages: [{ duration: '30s', target: 150 }, { duration: '120s', target: 150 }], gracefulStop: '60s' }`,
		`"inscrever": { exec: 'lab_1_inscrever', executor: 'ramping-arrival-rate', timeUnit: '1m', startRate: 0, preAllocatedVUs: 25, maxVUs: 250, stages: [{ duration: '30s', target: 50 }, { duration: '120s', target: 50 }]`,
		"export function lab_1_inscrever(data)",
		"thresholds: {},",
		"sem_atendimento: m.dropped_iterations ? m.dropped_iterations.values.count : 0",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("faltou %q em:\n%s", want, js)
		}
	}
	// A flow alone also gets the arrival executor, never constant-vus.
	c.p.Scenarios = []string{"navegar"}
	_, js = readWrapper(t, c, c.roundLoad(ArrivalsScenario, 5), "x.json")
	if !strings.Contains(js, "'ramping-arrival-rate'") || strings.Contains(js, "constant-vus") {
		t.Errorf("fluxo único sem chegadas:\n%s", js)
	}
}

func TestArrivalsWrapperSituations(t *testing.T) {
	c := &runRunner{scenDir: t.TempDir(), p: Params{Scenarios: []string{"inscrever"}, Duration: "3m", Profile: ProfileArrivals, Situation: SituationOverload}}
	_, js := readWrapper(t, c, c.roundLoad(ArrivalsScenario, 100), "chegadas-100pm-resumo.json")
	for _, want := range []string{
		`"inscrever_antes": { exec: 'lab_0_inscrever', executor: 'ramping-arrival-rate', timeUnit: '1m', startRate: 100, preAllocatedVUs: 100, maxVUs: 1000, stages: [{ duration: '60s', target: 100 }], gracefulStop: '60s', tags: { fase: 'antes' } }`,
		`"inscrever_sobrecarga": { exec: 'lab_0_inscrever', executor: 'ramping-arrival-rate', timeUnit: '1m', startRate: 200, preAllocatedVUs: 100, maxVUs: 1000, stages: [{ duration: '60s', target: 200 }], gracefulStop: '60s', startTime: '60s', tags: { fase: 'sobrecarga' } }`,
		`"inscrever_recuperacao": { exec: 'lab_0_inscrever', executor: 'ramping-arrival-rate', timeUnit: '1m', startRate: 100, preAllocatedVUs: 100, maxVUs: 1000, stages: [{ duration: '60s', target: 100 }], gracefulStop: '60s', startTime: '120s', tags: { fase: 'recuperacao' } }`,
		"'http_req_duration{fase:recuperacao}': ['max>=0']",
		"'http_req_failed{fase:antes}': ['rate>=0']",
		"'http_reqs{fase:sobrecarga}': ['count>=0']",
		"json.fases = fases",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("faltou %q em:\n%s", want, js)
		}
	}

	c.p.Situation, c.p.Ramp, c.p.Duration = SituationOpening, 10, "1m"
	_, js = readWrapper(t, c, c.roundLoad(ArrivalsScenario, 100), "x.json")
	if !strings.Contains(js, "startRate: 0, preAllocatedVUs: 50, maxVUs: 500, stages: [{ duration: '10s', target: 20 }, { duration: '20s', target: 20 }, { duration: '10s', target: 100 }, { duration: '30s', target: 100 }]") {
		t.Errorf("abertura:\n%s", js)
	}
	if strings.Contains(js, "tags: { fase") || !strings.Contains(js, "thresholds: {},") {
		t.Errorf("só a sobrecarga separa fases:\n%s", js)
	}
}

func TestArrivalVUs(t *testing.T) {
	for _, tc := range []struct{ rate, pre, max int }{{1, 1, 10}, {60, 30, 300}, {1000, 500, 1000}} {
		if pre, m := arrivalVUs(tc.rate); pre != tc.pre || m != tc.max {
			t.Errorf("arrivalVUs(%d) = %d, %d; esperado %d, %d", tc.rate, pre, m, tc.pre, tc.max)
		}
	}
}

func TestValidateArrivals(t *testing.T) {
	u := &Upload{DB: "mysql", Detection: Detection{Scenarios: []string{"navegar", "inscrever"}, SuggestedPHP: "8.4", DockerPort: 80}}
	for _, tc := range []struct {
		situation string
		levels    []int
		duration  string
		ok        bool
	}{
		{"", []int{50, 5000}, "2m", true},
		{SituationOpening, []int{100}, "1m", true},
		{SituationOverload, []int{100}, "30s", false},
		{SituationOverload, []int{100}, "1m", true},
		{SituationHour, []int{100, 200}, "1m", false},
		{"tempestade", []int{100}, "1m", false},
		{"", []int{1, 10}, "1m", false}, // fewer people than flows
		{"", []int{30000}, "1m", false},
	} {
		p := DefaultParams(u)
		p.Profile, p.Situation, p.Levels, p.Duration = ProfileArrivals, tc.situation, tc.levels, tc.duration
		if err := validate(u, &p); (err == nil) != tc.ok {
			t.Errorf("situação %q níveis %v %s: %v", tc.situation, tc.levels, tc.duration, err)
		}
	}
	p := DefaultParams(u)
	p.Profile, p.Situation, p.Levels = ProfileArrivals, SituationHour, []int{300}
	if err := validate(u, &p); err != nil || p.Duration != "60m" {
		t.Errorf("uma hora seguida: %v, duração %s", err, p.Duration)
	}
	if p.RoundBase(ArrivalsScenario, 300) != "chegadas-300pm" || p.LevelLabel(300) != "300 pessoas/min" {
		t.Errorf("nomes: %s · %s", p.RoundBase(ArrivalsScenario, 300), p.LevelLabel(300))
	}
	q := DefaultParams(u)
	q.Situation = SituationOpening
	if err := validate(u, &q); err != nil || q.Situation != "" {
		t.Errorf("situação fora de chegadas deveria sumir: %v %q", err, q.Situation)
	}
}

func TestValidateTargetGroups(t *testing.T) {
	u := &Upload{DB: "mysql", Detection: Detection{Scenarios: []string{"navegar"}, SuggestedPHP: "8.4", DockerPort: 80}}
	p := DefaultParams(u)
	p.Targets = Targets{P95Ms: 2000, MaxMs: 10000, Groups: []TargetGroup{{Name: " Etapas ", Prefix: "POST /inscricao", P95Ms: 3000}}}
	if err := validate(u, &p); err != nil || p.Targets.Groups[0].Name != "Etapas" {
		t.Fatalf("grupo válido: %v %+v", err, p.Targets)
	}
	for _, g := range []TargetGroup{{Prefix: "POST /x", P95Ms: 1}, {Name: "x", P95Ms: 1}, {Name: "x", Prefix: "GET /"}} {
		p.Targets.Groups = []TargetGroup{g}
		if validate(u, &p) == nil {
			t.Errorf("aceitou grupo %+v", g)
		}
	}
	p.Targets.Groups, p.Targets.MaxMs = nil, -1
	if validate(u, &p) == nil {
		t.Error("aceitou max_ms negativo")
	}
	p.Targets.MaxMs = 0
	p.Targets.Groups = make([]TargetGroup, 30)
	for i := range p.Targets.Groups {
		p.Targets.Groups[i] = TargetGroup{Name: fmt.Sprintf("g%d", i), Prefix: "GET /", P95Ms: 1000}
	}
	if err := validate(u, &p); err != nil {
		t.Errorf("rejeitou 30 grupos: %v", err)
	}
	p.Targets.Groups = append(p.Targets.Groups, TargetGroup{Name: "g31", Prefix: "GET /", P95Ms: 1000})
	if validate(u, &p) == nil {
		t.Error("aceitou 31 grupos de metas")
	}
}

func TestReadLevelGroupsMaxAndDropped(t *testing.T) {
	dir := t.TempDir()
	lines := []string{}
	for range 20 {
		lines = append(lines, request("GET /inicio", 300, true, ""), request("POST /inscricao/{id}/etapa", 2500, true, ""))
	}
	lines = append(lines, request("POST /inscricao/{id}/anexo", 12000, true, ""))
	writeCollection(t, dir, "chegadas-60pm", lines...)
	targets := Targets{P95Ms: 2000, ErrorsPct: 0, ChecksPct: 99, MaxMs: 10000,
		Groups: []TargetGroup{{Name: "Etapas do formulário", Prefix: "POST /inscricao", P95Ms: 3000}, {Name: "Relatórios", Prefix: "GET /relatorio", P95Ms: 5000}}}
	n, err := readLevel(dir, "chegadas-60pm", 60, 60, steadyWindow{}, targets, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	// The general target covers only the requests outside the groups.
	if n.P95Rest != 300 || n.StatusP95 != LevelOK {
		t.Errorf("demais: p95 %v status %s", n.P95Rest, n.StatusP95)
	}
	if len(n.Groups) != 2 || n.Groups[0].Requests != 21 || n.Groups[0].P95 != 2500 || n.Groups[0].Status != LevelOK || n.Groups[1].Status != LevelInfo {
		t.Errorf("grupos: %+v", n.Groups)
	}
	if n.StatusMax != LevelWarning || n.Status != LevelWarning {
		t.Errorf("máximo de 12 s com meta de 10 s: status_max %s, status %s", n.StatusMax, n.Status)
	}
	for _, ep := range n.Endpoints {
		if ep.Name == "POST /inscricao/{id}/etapa" && ep.Status != LevelOK {
			t.Errorf("endpoint do grupo avaliado pela meta geral: %+v", ep)
		}
	}

	writeCollection(t, dir, "chegadas-120pm", request("GET /inicio", 100, true, ""), droppedPoint("navegar"), droppedPoint("navegar"))
	n, err = readLevel(dir, "chegadas-120pm", 120, 60, steadyWindow{}, Targets{P95Ms: 2000, ChecksPct: 99}, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if n.Dropped != 2 || n.Status != LevelCritical || !strings.Contains(strings.Join(failureReasons(n, Targets{P95Ms: 2000}), ";"), "2 pessoas sem atendimento") {
		t.Errorf("sem atendimento: %d, status %s", n.Dropped, n.Status)
	}
}

func TestReadLevelOverloadPhases(t *testing.T) {
	dir := t.TempDir()
	targets := Targets{P95Ms: 1000, ErrorsPct: 1, ChecksPct: 99}
	write := func(base string, after float64) {
		var lines []string
		for i := range 10 {
			lines = append(lines, request("GET /a", 200, true, "antes"), request("GET /a", 3000, i > 0, "sobrecarga"), request("GET /a", after, true, "recuperacao"))
		}
		lines = append(lines, droppedPoint("navegar_sobrecarga"))
		writeCollection(t, dir, base, lines...)
	}
	write("chegadas-100pm", 250)
	n, err := readLevel(dir, "chegadas-100pm", 100, 180, steadyWindow{}, targets, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(n.Phases) != 3 || n.Phases[1].Name != "sobrecarga" || n.Phases[1].Dropped != 1 || n.Phases[1].ErrorsPct != 10 || n.Phases[0].Dropped != 0 {
		t.Fatalf("fases: %+v", n.Phases)
	}
	// The overload itself hurts (errors, dropped), but the level passes: before within targets, recovered.
	if n.Recovered == nil || !*n.Recovered || n.Status != LevelOK {
		t.Errorf("recuperou=%v status=%s", n.Recovered, n.Status)
	}
	write("chegadas-200pm", 2500)
	n, _ = readLevel(dir, "chegadas-200pm", 200, 180, steadyWindow{}, targets, nil, 0)
	if n.Recovered == nil || *n.Recovered || n.Status != LevelCritical {
		t.Errorf("sem recuperação: recuperou=%v status=%s", n.Recovered, n.Status)
	}
}

func TestArrivalsReportCapacity(t *testing.T) {
	l := testLab(t)
	e := &Run{ID: "20260101-120000-chegadas", Params: Params{Scenarios: []string{"navegar", "inscrever"}, Levels: []int{60, 120, 240},
		Duration: "1m", Targets: Targets{P95Ms: 2000, ErrorsPct: 0, ChecksPct: 99}, Profile: ProfileArrivals, Situation: SituationNormal}}
	dir := l.RunDir(e.ID)
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := l.Save(e); err != nil {
		t.Fatal(err)
	}
	writeCollection(t, dir, "chegadas-60pm", request("GET /inicio", 300, true, ""))
	writeCollection(t, dir, "chegadas-120pm", request("GET /inicio", 900, true, ""))
	writeCollection(t, dir, "chegadas-240pm", request("GET /inicio", 900, true, ""), droppedPoint("inscrever"))
	r, err := l.GenerateReport(e, 2)
	if err != nil {
		t.Fatal(err)
	}
	if r.Incomplete || len(r.Scenarios) != 1 || r.Scenarios[0].Name != ArrivalsScenario || r.Scenarios[0].Capacity != 120 {
		t.Fatalf("relatório: %+v %v", r.Scenarios, r.CollectionFailures)
	}
	if r.Profile != ProfileArrivals || r.Situation != SituationNormal {
		t.Errorf("perfil no relatório: %q %q", r.Profile, r.Situation)
	}
	if r.Verdict.Title != "Capacidade: 120 pessoas/min atendidas com tempo bom" || !strings.Contains(r.Verdict.Summary, "A partir de 240 pessoas/min: 1 pessoa sem atendimento") {
		t.Errorf("veredito: %+v", r.Verdict)
	}
	found := false
	for _, f := range r.Findings {
		found = found || f.Title == "Pessoas sem atendimento com 240 pessoas/min"
	}
	if !found {
		t.Errorf("achado de pessoas sem atendimento ausente: %+v", r.Findings)
	}
}

func TestDefaultParamsFollowsDockerfile(t *testing.T) {
	u := &Upload{DB: "mysql", Detection: Detection{Scenarios: []string{"a"}, SuggestedPHP: "8.4", Dockerfile: true, DockerPort: 8080}}
	if p := DefaultParams(u); p.Environment != EnvDockerfile || p.AppPort != 8080 {
		t.Errorf("só Dockerfile: %s porta %d", p.Environment, p.AppPort)
	}
	u.Detection.Compose = &ComposeInfo{File: "compose.yaml", Entry: "web", Artisan: "app", EntryPort: 80,
		Services: []ComposeService{{Name: "web"}, {Name: "app"}}}
	if p := DefaultParams(u); p.Environment != EnvCompose {
		t.Errorf("compose entendido vem antes do Dockerfile: %s", p.Environment)
	}
	u.Detection.Compose.Error = "inválido"
	if p := DefaultParams(u); p.Environment != EnvDockerfile {
		t.Errorf("compose ilegível cai no Dockerfile: %s", p.Environment)
	}
	u.Detection.Dockerfile, u.Detection.Compose = false, nil
	if p := DefaultParams(u); p.Environment != EnvDefault {
		t.Errorf("sem nada: %s", p.Environment)
	}
}
