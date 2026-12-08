package lab

import (
	"fmt"
	"testing"
	"time"
)

// k6 output of a mixed round with ramp 5s and duration 30s (execution
// 20261115-003128-portal-exemplo): setup() ran before the scenarios; during the ramp
// all VUs logged in at once (slow); the constant load followed; after ramp+duration the
// in-flight iterations finished against an idle system (fast).
var steadyT0 = time.Date(2026, 11, 15, 3, 30, 0, 0, time.UTC)

// k6Request is a request that started offset seconds after steadyT0 and took ms; k6 writes
// the point at the end of the request. status 500 marks it as an error.
func k6Request(name string, offset, ms float64, status int, scenario string) string {
	end := steadyT0.Add(time.Duration((offset*1000 + ms) * float64(time.Millisecond)))
	tags := fmt.Sprintf(`"name":%q,"status":"%d","expected_response":"%v"`, name, status, status < 400)
	if scenario != "" {
		tags += fmt.Sprintf(`,"scenario":%q,"group":""`, scenario)
	} else {
		tags += `,"group":"::setup"`
	}
	return fmt.Sprintf(`{"metric":"http_req_duration","type":"Point","data":{"time":%q,"value":%v,"tags":{%s}}}`,
		end.Format(time.RFC3339Nano), ms, tags)
}

func k6Blocked(name string, offset, ms, blocked float64) string {
	end := steadyT0.Add(time.Duration((offset*1000 + ms) * float64(time.Millisecond)))
	return fmt.Sprintf(`{"metric":"http_req_blocked","type":"Point","data":{"time":%q,"value":%v,"tags":{"name":%q,"scenario":"misto"}}}`,
		end.Format(time.RFC3339Nano), blocked, name)
}

func k6Check(ok bool, offset float64) string {
	v := 0
	if ok {
		v = 1
	}
	return fmt.Sprintf(`{"metric":"checks","type":"Point","data":{"time":%q,"value":%d,"tags":{"check":"fluxo concluído","scenario":"misto"}}}`,
		steadyT0.Add(time.Duration(offset*float64(time.Second))).Format(time.RFC3339Nano), v)
}

func steadyRound() []string {
	// setup() reads the mass of data at T0+0.5s, before the scenarios (no scenario tag).
	lines := []string{k6Request("GET /massa", 0.5, 800, 200, "")}
	// Ramp [1s, 6s): the first users log in at once. 10 requests of ~5s, one error.
	for i := range 10 {
		status := 200
		if i == 3 {
			status = 500
		}
		lines = append(lines, k6Request("POST /login", 1+float64(i)*0.5, 5000, status, "misto"), k6Check(status == 200, 1+float64(i)*0.5))
	}
	// Constant load [6s, 36s): 20 requests, 1000 to 1950 ms.
	for i := range 20 {
		lines = append(lines, k6Request("GET /painel", 6+float64(i)*1.4, 1000+50*float64(i), 200, "misto"), k6Check(true, 7+float64(i)*1.4))
	}
	// Drain, after 36s: the iterations in flight finish against an idle system (17 ms).
	for i := range 15 {
		status := 200
		if i == 0 {
			status = 500
		}
		lines = append(lines, k6Request("GET /painel", 36+float64(i)*0.5, 17, status, "misto"), k6Check(status == 200, 36+float64(i)*0.5))
	}
	lines = append(lines, `{"metric":"iterations","type":"Point","data":{"time":"2026-11-15T03:30:40Z","value":1,"tags":{"scenario":"misto"}}}`,
		droppedPoint("misto"))
	return lines
}

func TestReadLevelMeasuresPercentilesOnSteadyWindow(t *testing.T) {
	dir := t.TempDir()
	writeCollection(t, dir, "misto-42vus", steadyRound()...)
	win := steadyWindow{Ramp: 5, Duration: 30}
	n, err := readLevel(dir, "misto-42vus", 42, 35, win, defaultTargets, nil, 0)
	if err != nil {
		t.Fatal(err)
	}

	// The 20 requests of the constant load: 1000..1950 ms.
	if n.P50 != 1450 || n.P95 != 1900 || n.P99 != 1950 || n.Max != 1950 {
		t.Errorf("percentis do regime: p50=%v p95=%v p99=%v max=%v", n.P50, n.P95, n.P99, n.Max)
	}
	if n.Steady == nil || n.Steady.Samples != 20 || n.Steady.RampSec != 5 || n.Steady.DurationSec != 30 {
		t.Errorf("regime = %+v", n.Steady)
	}
	if want := 20.0 / 30; n.ReqPerSec != want {
		t.Errorf("vazão = %v, quer %v (requisições do regime sobre a janela)", n.ReqPerSec, want)
	}

	// Integrity covers the whole run: the errors of the ramp-up and of the drain count.
	if n.Requests != 46 {
		t.Errorf("requisições = %d, quer as 46 da rodada", n.Requests)
	}
	if want := 2.0 / 46 * 100; n.ErrorsPct != want {
		t.Errorf("erros = %v%%, quer %v%% (rampa e drenagem contam)", n.ErrorsPct, want)
	}
	if n.ChecksPct >= 100 || len(n.FailedChecks) != 1 || n.FailedChecks[0].N != 2 {
		t.Errorf("checks: %v%% %+v", n.ChecksPct, n.FailedChecks)
	}
	if n.Iterations != 1 || n.Dropped != 1 {
		t.Errorf("iterações=%d sem atendimento=%d", n.Iterations, n.Dropped)
	}

	byName := map[string]*EndpointReport{}
	for _, ep := range n.Endpoints {
		byName[ep.Name] = ep
	}
	painel, login := byName["GET /painel"], byName["POST /login"]
	if painel == nil || login == nil || byName["GET /massa"] == nil {
		t.Fatalf("endpoints: %+v", n.Endpoints)
	}
	// Req stays the total (error rate math); Samples says how many the percentiles used.
	if painel.Req != 35 || painel.Samples != 20 || painel.P95 != 1900 || painel.Errors != 1 {
		t.Errorf("painel: req=%d amostras=%d p95=%v erros=%d", painel.Req, painel.Samples, painel.P95, painel.Errors)
	}
	// Only the ramp-up has samples of the login: the endpoint falls back to all of them.
	if login.Req != 10 || login.Samples != 0 || login.P95 != 5000 || login.Errors != 1 || login.ErrorsPct != 10 {
		t.Errorf("login: req=%d amostras=%d p95=%v erros=%d", login.Req, login.Samples, login.P95, login.Errors)
	}
	if len(login.Codes) != 1 || login.Codes[0].Name != "500" {
		t.Errorf("códigos do login: %+v", login.Codes)
	}
	// setup() has no scenario tag: it neither starts the window nor shows as steady.
	if massa := byName["GET /massa"]; massa.P95 != 800 || massa.Samples != 0 {
		t.Errorf("setup: %+v", massa)
	}
}

// Without the steady window (pico, chegadas, older runs) every request counts, as before.
func TestReadLevelWithoutWindowKeepsAllRequests(t *testing.T) {
	dir := t.TempDir()
	writeCollection(t, dir, "pico-42vus", steadyRound()...)
	n, err := readLevel(dir, "pico-42vus", 42, 35, steadyWindow{}, defaultTargets, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if n.Steady != nil || n.Requests != 46 || n.Max != 5000 || n.P99 != 5000 {
		t.Errorf("sem janela: regime=%+v req=%d max=%v p99=%v", n.Steady, n.Requests, n.Max, n.P99)
	}
	if want := 46.0 / 35; n.ReqPerSec != want {
		t.Errorf("vazão = %v, quer %v", n.ReqPerSec, want)
	}
	for _, ep := range n.Endpoints {
		if ep.Samples != 0 {
			t.Errorf("%s: amostras = %d sem janela", ep.Name, ep.Samples)
		}
	}
}

func TestSteadyWindowByProfile(t *testing.T) {
	for profile, want := range map[string]steadyWindow{
		"":              {Ramp: 5, Duration: 30},
		ProfileStairs:   {Ramp: 5, Duration: 30},
		ProfileMixed:    {Ramp: 5, Duration: 30},
		ProfileSoak:     {Ramp: 5, Duration: 30},
		ProfileSpike:    {},
		ProfileArrivals: {},
	} {
		if got := (Params{Profile: profile, Ramp: 5, Duration: "30s"}).SteadyWindow(); got != want {
			t.Errorf("perfil %q: janela %+v, quer %+v", profile, got, want)
		}
	}
}

// With no request inside the window (a round shorter than the ramp, for instance) the level
// falls back to all its samples instead of vanishing.
func TestReadLevelFallsBackWhenWindowIsEmpty(t *testing.T) {
	dir := t.TempDir()
	writeCollection(t, dir, "misto-1vus",
		k6Request("GET /painel", 1, 400, 200, "misto"), k6Request("GET /painel", 2, 600, 200, "misto"))
	n, err := readLevel(dir, "misto-1vus", 1, 35, steadyWindow{Ramp: 30, Duration: 5}, defaultTargets, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if n.Steady != nil || n.Requests != 2 || n.Max != 600 || n.Endpoints[0].Samples != 0 {
		t.Errorf("fallback: regime=%+v req=%d max=%v ep=%+v", n.Steady, n.Requests, n.Max, n.Endpoints[0])
	}
	if want := 2.0 / 35; n.ReqPerSec != want {
		t.Errorf("vazão = %v, quer %v", n.ReqPerSec, want)
	}
}

// Setup requests alone must not define the start of the load: without any scenario-tagged
// point there is no window and everything counts.
func TestReadLevelWithoutScenarioPointsHasNoWindow(t *testing.T) {
	dir := t.TempDir()
	writeCollection(t, dir, "misto-1vus", k6Request("GET /massa", 1, 400, 200, ""), k6Request("GET /massa", 20, 600, 200, ""))
	n, err := readLevel(dir, "misto-1vus", 1, 35, steadyWindow{Ramp: 5, Duration: 30}, defaultTargets, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if n.Steady != nil || n.Requests != 2 {
		t.Errorf("regime=%+v req=%d", n.Steady, n.Requests)
	}
}

// The connection wait that k6 reports apart (http_req_blocked) is part of the wait and of the
// start of the request: a request that waited 900 ms for a connection during the ramp-up
// started in the ramp-up, even if its http_req_duration alone would fit the window.
func TestReadLevelWindowIncludesConnectionWait(t *testing.T) {
	dir := t.TempDir()
	writeCollection(t, dir, "misto-5vus",
		k6Request("GET /a", 1, 100, 200, "misto"),
		// ends at 6.5s with 100 ms + 900 ms waiting: started at 5.5s, before the window.
		k6Request("GET /a", 6.4, 100, 200, "misto"), k6Blocked("GET /a", 6.4, 100, 900),
		// ends at 8.1s with 100 ms + 400 ms waiting: started at 7.6s, inside.
		k6Request("GET /a", 8, 100, 200, "misto"), k6Blocked("GET /a", 8, 100, 400))
	n, err := readLevel(dir, "misto-5vus", 5, 35, steadyWindow{Ramp: 5, Duration: 30}, defaultTargets, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if n.Steady == nil || n.Steady.Samples != 1 || n.P95 != 500 || n.Max != 500 || n.ConnectP95 != 400 {
		t.Errorf("espera de conexão: regime=%+v p95=%v max=%v conexão=%v", n.Steady, n.P95, n.Max, n.ConnectP95)
	}
	if n.Requests != 3 {
		t.Errorf("requisições = %d", n.Requests)
	}
}

// Group targets and the rest of the requests also use the steady window.
func TestReadLevelGroupsUseSteadyWindow(t *testing.T) {
	dir := t.TempDir()
	lines := []string{k6Request("POST /etapa", 1, 9000, 200, "misto"), k6Request("GET /inicio", 1, 8000, 200, "misto")}
	for i := range 10 {
		lines = append(lines, k6Request("POST /etapa", 6+float64(i), 2000, 200, "misto"), k6Request("GET /inicio", 6+float64(i), 300, 200, "misto"))
	}
	lines = append(lines, k6Request("GET /inicio", 40, 10, 200, "misto"))
	writeCollection(t, dir, "misto-10vus", lines...)
	targets := Targets{P95Ms: 2000, ChecksPct: 99, Groups: []TargetGroup{{Name: "Etapas", Prefix: "POST /etapa", P95Ms: 3000}}}
	n, err := readLevel(dir, "misto-10vus", 10, 35, steadyWindow{Ramp: 5, Duration: 30}, targets, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if n.P95Rest != 300 || len(n.Groups) != 1 || n.Groups[0].P95 != 2000 || n.Groups[0].Requests != 11 || n.Groups[0].Samples != 10 {
		t.Errorf("grupos: p95 demais=%v %+v", n.P95Rest, n.Groups)
	}
}
