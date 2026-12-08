package lab

import (
	"bufio"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	LevelOK       = "ok"
	LevelWarning  = "atencao"
	LevelCritical = "critico"
	LevelInfo     = "info"
)

type Report struct {
	Incomplete         bool      `json:"incompleto,omitempty"`
	CollectionFailures []string  `json:"falhas_coleta,omitempty"`
	GeneratedAt        time.Time `json:"gerado_em"`
	Targets            Targets   `json:"metas"`
	DB                 string    `json:"banco"`
	// SlowSec: threshold (s) from which slow requests had their stack recorded.
	SlowSec int `json:"limite_lenta_s,omitempty"`
	// Load profile and situation (chegadas) of the run; empty in older reports (escada).
	Profile   string            `json:"perfil,omitempty"`
	Situation string            `json:"situacao,omitempty"`
	Verdict   Verdict           `json:"veredito"`
	Findings  []Finding         `json:"achados"`
	Scenarios []*ScenarioReport `json:"cenarios"`
	// Queues consumed by some worker (to point out queues without a worker).
	WorkerQueues []string `json:"filas_com_worker"`
}

type Verdict struct {
	Level   string `json:"nivel"`
	Title   string `json:"titulo"`
	Summary string `json:"resumo"`
}

type Finding struct {
	Level      string `json:"nivel"`
	Title      string `json:"titulo"`
	Detail     string `json:"detalhe"`
	Suggestion string `json:"sugestao,omitempty"`
}

type ScenarioReport struct {
	Name     string         `json:"nome"`
	Capacity int            `json:"capacidade"` // highest level meeting targets (0: none)
	Levels   []*LevelReport `json:"niveis"`
}

type LevelReport struct {
	VUs         int     `json:"vus"`
	Base        string  `json:"base"`
	Requests    int     `json:"requisicoes"`
	ReqPerSec   float64 `json:"req_s"`
	DurationSec float64 `json:"duracao_s"`
	IterPerSec  float64 `json:"iteracoes_s"`
	ErrorsPct   float64 `json:"erros_pct"`
	ChecksPct   float64 `json:"checks_pct"`
	HasChecks   bool    `json:"tem_checks"`
	P50         float64 `json:"p50"`
	P95         float64 `json:"p95"`
	P99         float64 `json:"p99"`
	// p95 of connection wait time alone (DNS, TCP, TLS and server accept queue);
	// already included in P50/P95/P99/Max, which measure total user wait time.
	ConnectP95 float64 `json:"p95_conexao"`
	Max        float64 `json:"max"`
	// Maximum over the entire round, including ramp/drain, for incident reproduction.
	FullMax      float64           `json:"max_total,omitempty"`
	StatusP95    string            `json:"status_p95"`
	StatusErrors string            `json:"status_erros"`
	StatusChecks string            `json:"status_checks"`
	Status       string            `json:"status"`
	Endpoints    []*EndpointReport `json:"endpoints"`
	FailedChecks []NameCount       `json:"checks_falhos,omitempty"`
	Resources    []Resource        `json:"recursos"`
	FPM          *FPMReport        `json:"fpm,omitempty"`
	Queries      []queryGroup      `json:"queries,omitempty"`
	TotalQueries int               `json:"queries_total"`
	Plans        []QueryPlan       `json:"planos,omitempty"`
	AppRoutes    []AppRoute        `json:"rotas_app,omitempty"` // measured by the application's provider
	Queues       []NameCount       `json:"filas,omitempty"`     // pending jobs per queue at end of round
	FailedJobs   int               `json:"jobs_falhos"`
	HasQueues    bool              `json:"tem_filas"`
	OOM          bool              `json:"oom"`
	Restarts     int               `json:"reinicios"`
	GeneratorPct float64           `json:"gerador_pct"`
	HasHTML      bool              `json:"tem_html"`
	// Completed iterations: in the chegadas profile, people who finished the journey.
	Iterations int `json:"iteracoes,omitempty"`
	// Arrivals k6 could not start (dropped_iterations): "pessoas sem atendimento".
	Dropped int `json:"sem_atendimento,omitempty"`
	// Targets added later: no request above max_ms, and per-group p95. With groups,
	// the general p95 target is evaluated on the requests outside them (P95Rest).
	StatusMax string        `json:"status_max,omitempty"`
	P95Rest   float64       `json:"p95_demais,omitempty"`
	Groups    []GroupReport `json:"grupos,omitempty"`
	// sobrecarga situation: each phase measured apart and whether it recovered.
	Phases    []PhaseReport `json:"fases,omitempty"`
	Recovered *bool         `json:"recuperou,omitempty"`
	// Set when the latencies and the throughput were measured only on the steady window
	// (constant-load profiles); errors, codes, checks and iterations cover the whole run.
	Steady *SteadyReport `json:"regime,omitempty"`
	// Where the slow and failed requests were stuck: PHP log (fatal errors, killed
	// processes, stacks of slow requests), database sessions caught waiting and PHP
	// processes caught in a request past the slow threshold.
	PHP        *PHPReport       `json:"php,omitempty"`
	DBWaits    *DBWaitReport    `json:"banco_esperas,omitempty"`
	Stuck      *StuckReport     `json:"php_presos,omitempty"`
	Collection CollectionReport `json:"coleta,omitempty"`
	// Logins and logouts per flow against its iterations: a flow meant to reuse the
	// session that logs in on every iteration measures bcrypt, not the screens.
	Sessions []SessionUse `json:"sessoes,omitempty"`
}

// SessionUse counts, for one flow of the round, iterations, logins and logouts.
type SessionUse struct {
	Scenario   string `json:"cenario"`
	Iterations int    `json:"iteracoes"`
	Logins     int    `json:"logins"`
	Logouts    int    `json:"logouts"`
}

// SteadyReport describes the window the latencies of a level were measured on: requests
// that started after the ramp-up and before the end of the constant load.
type SteadyReport struct {
	RampSec     float64 `json:"rampa_s"`
	DurationSec float64 `json:"duracao_s"`
	Samples     int     `json:"amostras"` // requests of the window, basis of the level percentiles
}

// GroupReport is a group target evaluated in a level: p95 of all its requests.
type GroupReport struct {
	Name     string  `json:"nome"`
	Prefix   string  `json:"prefixo"`
	TargetMs float64 `json:"meta_ms"`
	Requests int     `json:"requisicoes"`
	// Requests the p95 used, when the steady window left some out.
	Samples int     `json:"amostras,omitempty"`
	P95     float64 `json:"p95"`
	Status  string  `json:"status"`
}

// PhaseReport is one phase of the sobrecarga situation (antes, sobrecarga, recuperacao).
type PhaseReport struct {
	Name      string  `json:"fase"`
	Requests  int     `json:"requisicoes"`
	P95       float64 `json:"p95"`
	ErrorsPct float64 `json:"erros_pct"`
	Dropped   int     `json:"sem_atendimento"`
}

func (n *LevelReport) QueriesPerReq() float64 {
	if n.Requests == 0 {
		return 0
	}
	return float64(n.TotalQueries) / float64(n.Requests)
}

func (n *LevelReport) Resource(service string) *Resource {
	for i := range n.Resources {
		if n.Resources[i].Service == service {
			return &n.Resources[i]
		}
	}
	return nil
}

type EndpointReport struct {
	Name string `json:"nome"`
	// Req is every request of the run (basis of the error rate); Samples, only when the
	// percentiles used fewer (the steady window), is how many they used.
	Req       int         `json:"req"`
	Samples   int         `json:"amostras,omitempty"`
	Errors    int         `json:"erros"`
	ErrorsPct float64     `json:"erros_pct"`
	P50       float64     `json:"p50"`
	P95       float64     `json:"p95"`
	P99       float64     `json:"p99"`
	Max       float64     `json:"max"`
	Status    string      `json:"status"`
	Codes     []NameCount `json:"codigos,omitempty"` // HTTP status codes of error responses
}

type NameCount struct {
	Name string `json:"nome"`
	N    int    `json:"n"`
}

type Resource struct {
	Service  string  `json:"servico"`
	CPUAvg   float64 `json:"cpu_med"`
	CPUMax   float64 `json:"cpu_max"`
	CPULimit float64 `json:"limite_cpu"` // in % of a core (200 = 2 cores)
	MemMax   float64 `json:"mem_max"`
	MemLimit float64 `json:"limite_mem"`
}

func (r Resource) CPUUsage() float64 {
	if r.CPULimit == 0 {
		return 0
	}
	return r.CPUAvg / r.CPULimit * 100
}

// CPUPeak is the highest sample, in % of the CPU limit (above 100 when the sample
// overshoots the quota).
func (r Resource) CPUPeak() float64 {
	if r.CPULimit == 0 {
		return 0
	}
	return r.CPUMax / r.CPULimit * 100
}

func (r Resource) MemUsage() float64 {
	if r.MemLimit == 0 {
		return 0
	}
	return r.MemMax / r.MemLimit * 100
}

type FPMReport struct {
	Processes int `json:"processos"`
	ActiveMax int `json:"ativos_max"`
	QueueMax  int `json:"fila_max"`
	Exhausted int `json:"esgotou"` // times it hit the process limit in this round
	// PHP peak memory of the largest request, and the largest sum over the processes'
	// last requests in a sample (estimate of PHP memory with all processes busy); bytes.
	ReqMemMax float64 `json:"memoria_req_max,omitempty"`
	MemSumMax float64 `json:"memoria_soma_max,omitempty"`
}

// GenerateReport reads the results of each round, evaluates targets and persists the report.
func (l *Lab) GenerateReport(e *Run, generatorCPUs int) (*Report, error) {
	dir := l.RunDir(e.ID)
	p := e.Params
	r := &Report{GeneratedAt: time.Now(), Targets: p.Targets, DB: p.DB, Profile: p.Profile, Situation: p.Situation, SlowSec: p.SlowSeconds()}
	if p.Worker {
		for _, w := range p.Workers {
			r.WorkerQueues = append(r.WorkerQueues, strings.Split(w.Queues, ",")...)
		}
	}
	limits := runLimits(e, generatorCPUs)
	// Total round time (gradual ramp-up + constant load), basis for per-second rates.
	dur := float64(parseSeconds(p.Duration) + p.Ramp)

	for _, name := range p.RoundScenarios() {
		rc := &ScenarioReport{Name: name}
		for _, vus := range p.Levels {
			base := p.RoundBase(name, vus)
			n, err := readLevel(dir, base, vus, dur, p.SteadyWindow(), p.Targets, limits, fpmProcesses(p))
			if err != nil {
				r.Incomplete = true
				r.CollectionFailures = append(r.CollectionFailures, fmt.Sprintf("%s: %v", base, err))
				continue
			}
			rc.Levels = append(rc.Levels, n)
		}
		for _, n := range rc.Levels {
			if n.Status != LevelOK {
				break
			}
			rc.Capacity = n.VUs
		}
		if len(rc.Levels) > 0 {
			r.Scenarios = append(r.Scenarios, rc)
		}
	}
	if len(r.Scenarios) > 0 {
		evaluate(r)
	}
	if r.Incomplete || len(r.Scenarios) == 0 {
		r.Incomplete = true
		r.Verdict = Verdict{Level: LevelCritical, Title: "Coleta incompleta: capacidade não validada", Summary: strings.Join(r.CollectionFailures, "; ")}
		r.Findings = append([]Finding{{Level: LevelCritical, Title: "Rodadas inválidas foram excluídas", Detail: r.Verdict.Summary, Suggestion: "Confira a saída e o estado do container k6; repita os níveis inválidos."}}, r.Findings...)
		// A gap in collection cannot certify subsequent levels.
		for _, rc := range r.Scenarios {
			rc.Capacity = 0
		}
	}
	if l.Demo {
		r.Verdict.Title = "Demonstração: " + r.Verdict.Title
		r.Verdict.Summary = demoWarning + " " + r.Verdict.Summary
		r.Findings = append([]Finding{{Level: LevelInfo, Title: "Métricas simuladas", Detail: demoWarning}}, r.Findings...)
	}

	b, err := json.Marshal(r)
	if err != nil {
		return nil, err
	}
	return r, l.DB.SaveReport(e.ID, b)
}

// runLimits returns the CPU (% of a core) and memory limit of each
// measured service, by its metrics label.
func runLimits(e *Run, generatorCPUs int) map[string][2]float64 {
	p := e.Params
	limits := map[string][2]float64{
		"app":       {parseCPU(p.AppCPU) * 100, resourceBytes(p.AppMem)},
		"db":        {parseCPU(p.DBCPU) * 100, resourceBytes(p.DBMem)},
		"web":       {100, 256 << 20},
		"worker":    {50, 512 << 20},
		"agendador": {25, 256 << 20},
		"redis":     {50, 256 << 20},
		"k6":        {float64(generatorCPUs) * 100, 1 << 30},
	}
	if p.Worker {
		for i, w := range p.Workers {
			limits[w.Service(i)] = [2]float64{parseCPU(w.CPU) * 100, resourceBytes(w.Mem)}
		}
	}
	// New runs record the limit of each service that ran (including those from project compose).
	if len(e.Limits) > 0 {
		limits = map[string][2]float64{"k6": limits["k6"]}
		for k, v := range e.Limits {
			limits[k] = v
		}
	}
	return limits
}

func (l *Lab) ReadReport(id string) (*Report, error) {
	b, err := l.DB.LoadReport(id)
	if err != nil {
		return nil, err
	}
	var r Report
	return &r, json.Unmarshal(b, &r)
}

func parseCPU(s string) float64 {
	v, _ := strconv.ParseFloat(s, 64)
	return v
}

type k6Point struct {
	Type   string `json:"type"`
	Metric string `json:"metric"`
	Data   struct {
		Time  string            `json:"time"`
		Value float64           `json:"value"`
		Tags  map[string]string `json:"tags"`
	} `json:"data"`
}

// sample is one HTTP request: end is the k6 point time (the request end) in ms since the
// epoch, NaN when unreadable; dur includes the connection wait.
type sample struct {
	end, dur, wait float64
	hasWait        bool
	inScenario     bool // not from setup()/teardown(): defines the start of the load
}

func (s sample) start() float64 { return s.end - s.dur }

type endpointAccum struct {
	samples []sample
	errors  int
	codes   map[string]int
}

// steadyWindow is the part of a round the latencies are measured on: the constant load,
// without the ramp-up (every user logs in at once) and without the drain (gracefulStop
// lets the last iterations finish against an idle system). The zero value measures
// everything, as the pico and chegadas profiles do.
type steadyWindow struct {
	Ramp, Duration float64 // seconds
}

// SteadyWindow is the window of the params' load profile.
func (p Params) SteadyWindow() steadyWindow {
	switch p.LoadProfile() {
	case ProfileStairs, ProfileMixed, ProfileSoak:
		return steadyWindow{Ramp: float64(p.Ramp), Duration: float64(parseSeconds(p.Duration))}
	}
	return steadyWindow{}
}

// bounds returns the window [lo, hi) in ms. t0 is the earliest request start of the
// scenarios; setup() runs before them and does not count.
func (w steadyWindow) bounds(endpoints map[string]*endpointAccum) (lo, hi float64, ok bool) {
	if w.Duration <= 0 {
		return 0, 0, false
	}
	t0 := math.Inf(1)
	for _, a := range endpoints {
		for _, s := range a.samples {
			if s.inScenario && !math.IsNaN(s.end) {
				t0 = min(t0, s.start())
			}
		}
	}
	if math.IsInf(t0, 1) {
		return 0, 0, false
	}
	lo = t0 + w.Ramp*1000
	return lo, lo + w.Duration*1000, true
}

// pick keeps the samples that started inside [lo, hi); with none inside (or no window),
// every sample, so that the endpoint does not vanish from the report.
func pick(samples []sample, lo, hi float64, windowed bool) ([]sample, bool) {
	if windowed {
		var in []sample
		for _, s := range samples {
			if st := s.start(); st >= lo && st < hi {
				in = append(in, s)
			}
		}
		if len(in) > 0 {
			return in, true
		}
	}
	return samples, false
}

// sortedDurations returns the durations sorted, ready for percentile.
func sortedDurations(samples []sample) []float64 {
	d := make([]float64, len(samples))
	for i, s := range samples {
		d[i] = s.dur
	}
	sort.Float64s(d)
	return d
}

// k6Millis converts the k6 point time (RFC 3339) to ms since the epoch; NaN if invalid.
func k6Millis(s string) float64 {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return math.NaN()
	}
	return float64(t.UnixNano()) / 1e6
}

type phaseAccum struct {
	times           []float64
	errors, dropped int
}

// readLevel reads the k6 output of a round. dur is the planned total time (ramp-up and
// load). Latencies and throughput come from the requests that started inside win; errors,
// codes, checks and iterations cover the whole run, so that a failure during the ramp-up or
// the drain does not disappear.
func readLevel(dir, base string, vus int, dur float64, win steadyWindow, targets Targets, limits map[string][2]float64, fpmMax int) (*LevelReport, error) {
	// New runs record the exit status, checked first: a generator killed mid-run leaves an
	// empty or truncated .json.gz, and a valid gzip file is not enough either if it
	// exited before the planned load finished.
	if b, err := os.ReadFile(filepath.Join(dir, base+"-k6-saida.json")); err == nil {
		var exit struct {
			Success bool   `json:"sucesso"`
			Cause   string `json:"causa"` // generator killed from outside (out of memory, signal)
		}
		if json.Unmarshal(b, &exit) != nil || !exit.Success {
			if exit.Cause != "" {
				return nil, errors.New(exit.Cause)
			}
			return nil, fmt.Errorf("gerador k6 terminou sem sucesso")
		}
		summary, summaryErr := os.ReadFile(filepath.Join(dir, base+"-resumo.json"))
		if summaryErr != nil || !json.Valid(summary) {
			return nil, fmt.Errorf("resumo final do k6 ausente ou inválido")
		}
	}
	f, err := os.Open(filepath.Join(dir, base+".json.gz"))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, err
	}
	defer gz.Close()
	n := &LevelReport{VUs: vus, Base: base}
	endpoints := map[string]*endpointAccum{}
	// Last read request: k6 writes points of a single request sequentially,
	// with the same time; connection wait (http_req_blocked) comes right after
	// duration and is added to it.
	var lastTime string
	var lastEndpoint *endpointAccum
	var lastPhase *phaseAccum
	var errorsCount, checksOk, checksTotal, iterations, dropped int
	failedChecks := map[string]int{}
	phases := map[string]*phaseAccum{}
	sessions := map[string]*SessionUse{}
	session := func(tags map[string]string) *SessionUse {
		name := flowName(tags["scenario"])
		if sessions[name] == nil {
			sessions[name] = &SessionUse{Scenario: name}
		}
		return sessions[name]
	}
	// Requests carry the "fase" tag; dropped_iterations only the scenario (<flow>_<fase>).
	phaseOf := func(tags map[string]string, bySuffix bool) *phaseAccum {
		name := tags["fase"]
		if name == "" && bySuffix {
			for _, ph := range OverloadPhases {
				if strings.HasSuffix(tags["scenario"], "_"+ph) {
					name = ph
				}
			}
		}
		if name == "" {
			return nil
		}
		if phases[name] == nil {
			phases[name] = &phaseAccum{}
		}
		return phases[name]
	}

	s := bufio.NewScanner(gz)
	s.Buffer(make([]byte, 1<<20), 16<<20)
	for s.Scan() {
		line := s.Bytes()
		// Cheap filter before JSON: only five metrics matter.
		var kind int
		switch {
		case bytesContains(line, `"metric":"http_req_duration"`):
			kind = 1
		case bytesContains(line, `"metric":"checks"`):
			kind = 2
		case bytesContains(line, `"metric":"iterations"`):
			kind = 3
		case bytesContains(line, `"metric":"http_req_blocked"`):
			kind = 4
		case bytesContains(line, `"metric":"dropped_iterations"`):
			kind = 5
		default:
			continue
		}
		var pt k6Point
		if json.Unmarshal(line, &pt) != nil || pt.Type != "Point" {
			continue
		}
		switch kind {
		case 1:
			tags := pt.Data.Tags
			name := endpointName(tags)
			a := endpoints[name]
			if a == nil {
				a = &endpointAccum{codes: map[string]int{}}
				endpoints[name] = a
			}
			a.samples = append(a.samples, sample{end: k6Millis(pt.Data.Time), dur: pt.Data.Value,
				inScenario: tags["scenario"] != "" && tags["group"] != "::setup" && tags["group"] != "::teardown"})
			lastTime, lastEndpoint, lastPhase = pt.Data.Time, a, phaseOf(tags, false)
			if tags["scenario"] != "" && tags["group"] != "::setup" && tags["group"] != "::teardown" {
				switch {
				case reLoginRequest.MatchString(name) && (tags["method"] == "" || tags["method"] == "POST"):
					session(tags).Logins++
				case reLogoutRequest.MatchString(name):
					session(tags).Logouts++
				}
			}
			if lastPhase != nil {
				lastPhase.times = append(lastPhase.times, pt.Data.Value)
			}
			if tags["expected_response"] == "false" {
				a.errors++
				errorsCount++
				if lastPhase != nil {
					lastPhase.errors++
				}
				code := tags["status"]
				if code == "" || code == "0" {
					code = "sem resposta"
				}
				a.codes[code]++
			}
		case 2:
			checksTotal++
			if pt.Data.Value >= 1 {
				checksOk++
			} else {
				failedChecks[pt.Data.Tags["check"]]++
			}
		case 3:
			iterations++
			if pt.Data.Tags["scenario"] != "" {
				session(pt.Data.Tags).Iterations++
			}
		case 4:
			// http_req_duration does not count time spent waiting for a connection. Without KeepAlive (or when
			// the server has no free process to accept), that's where queueing shows up.
			if pt.Data.Time == lastTime && lastEndpoint != nil {
				last := &lastEndpoint.samples[len(lastEndpoint.samples)-1]
				last.dur += pt.Data.Value
				last.wait, last.hasWait = pt.Data.Value, true
				if lastPhase != nil {
					lastPhase.times[len(lastPhase.times)-1] += pt.Data.Value
				}
				lastTime = ""
			}
		case 5:
			dropped += int(pt.Data.Value)
			if ph := phaseOf(pt.Data.Tags, true); ph != nil {
				ph.dropped += int(pt.Data.Value)
			}
		}
	}
	if err := s.Err(); err != nil {
		return nil, err
	}

	var all []sample
	for _, a := range endpoints {
		all = append(all, a.samples...)
	}
	if len(all) == 0 {
		return nil, fmt.Errorf("coleta sem requisições HTTP")
	}
	n.Requests, n.Iterations, n.Dropped = len(all), iterations, dropped
	lo, hi, hasWindow := win.bounds(endpoints)
	used, steady := pick(all, lo, hi, hasWindow)
	// The executor includes flow teardown in the summary rate. Using
	// only the planned duration inflates throughput, especially in smoke tests.
	if b, err := os.ReadFile(filepath.Join(dir, base+"-resumo.json")); err == nil {
		var summary struct {
			Requests  int     `json:"requisicoes"`
			ReqPerSec float64 `json:"req_s"`
		}
		if json.Unmarshal(b, &summary) == nil && summary.Requests == n.Requests && summary.ReqPerSec > 0 {
			dur = float64(summary.Requests) / summary.ReqPerSec
		}
	}
	n.DurationSec = dur
	n.ReqPerSec = float64(len(all)) / dur
	n.IterPerSec = float64(iterations) / dur
	if steady {
		// Only what started in the window, over the window's own length.
		n.ReqPerSec = float64(len(used)) / win.Duration
		n.Steady = &SteadyReport{RampSec: win.Ramp, DurationSec: win.Duration, Samples: len(used)}
	}
	n.ErrorsPct = float64(errorsCount) / float64(len(all)) * 100
	times := sortedDurations(used)
	n.P50, n.P95, n.P99, n.Max = percentile(times, 0.5), percentile(times, 0.95), percentile(times, 0.99), percentile(times, 1)
	for _, sample := range all {
		n.FullMax = max(n.FullMax, sample.dur)
	}
	var connections []float64
	for _, s := range used {
		if s.hasWait {
			connections = append(connections, s.wait)
		}
	}
	sort.Float64s(connections)
	n.ConnectP95 = percentile(connections, 0.95)
	n.HasChecks = checksTotal > 0
	n.ChecksPct = 100
	if n.HasChecks {
		n.ChecksPct = float64(checksOk) / float64(checksTotal) * 100
	}
	n.FailedChecks = sortCounts(failedChecks, 5)

	// With group targets, each group has its own p95 and the general target covers the rest.
	// Each endpoint contributes the samples its own percentiles used.
	groupSamples, groupTotal, rest := make([][]float64, len(targets.Groups)), make([]int, len(targets.Groups)), []float64{}
	for name, a := range endpoints {
		epUsed, _ := pick(a.samples, lo, hi, hasWindow)
		d := sortedDurations(epUsed)
		ep := &EndpointReport{Name: name, Req: len(a.samples), Errors: a.errors,
			ErrorsPct: float64(a.errors) / float64(len(a.samples)) * 100,
			P50:       percentile(d, 0.5), P95: percentile(d, 0.95), P99: percentile(d, 0.99), Max: percentile(d, 1),
			Codes: sortCounts(a.codes, 4)}
		if len(epUsed) != len(a.samples) {
			ep.Samples = len(epUsed)
		}
		epTargets := targets
		if g := targets.group(name); g >= 0 {
			epTargets.P95Ms = targets.Groups[g].P95Ms
			groupSamples[g] = append(groupSamples[g], d...)
			groupTotal[g] += len(a.samples)
		} else {
			rest = append(rest, d...)
		}
		ep.Status = worstLevel(classifyP95(ep.P95, epTargets), classifyErrors(ep.ErrorsPct, epTargets))
		n.Endpoints = append(n.Endpoints, ep)
	}
	// Slowest first.
	sort.Slice(n.Endpoints, func(i, j int) bool { return n.Endpoints[i].P95 > n.Endpoints[j].P95 })

	n.StatusP95 = classifyP95(n.P95, targets)
	if len(targets.Groups) > 0 {
		sort.Float64s(rest)
		n.P95Rest = percentile(rest, 0.95)
		n.StatusP95 = classifyP95(n.P95Rest, targets)
		for i, g := range targets.Groups {
			sort.Float64s(groupSamples[i])
			gr := GroupReport{Name: g.Name, Prefix: g.Prefix, TargetMs: g.P95Ms, Requests: groupTotal[i],
				P95: percentile(groupSamples[i], 0.95), Status: LevelInfo}
			if len(groupSamples[i]) != groupTotal[i] {
				gr.Samples = len(groupSamples[i])
			}
			if gr.Requests > 0 {
				gr.Status = classifyP95(gr.P95, Targets{P95Ms: g.P95Ms})
			}
			n.Groups = append(n.Groups, gr)
		}
	}
	n.StatusErrors = classifyErrors(n.ErrorsPct, targets)
	n.StatusChecks = LevelOK
	if n.HasChecks {
		n.StatusChecks = classifyChecks(n.ChecksPct, targets)
	}
	statuses := []string{n.StatusP95, n.StatusErrors, n.StatusChecks}
	if targets.MaxMs > 0 {
		n.StatusMax = classifyP95(n.Max, Targets{P95Ms: targets.MaxMs})
		statuses = append(statuses, n.StatusMax)
	}
	for _, g := range n.Groups {
		statuses = append(statuses, g.Status)
	}
	if n.Dropped > 0 {
		statuses = append(statuses, LevelCritical) // people arrived and were not even served
	}
	n.Status = worstLevel(statuses...)
	if len(phases) > 0 {
		evaluatePhases(n, phases, targets)
	}

	n.Resources = readResources(filepath.Join(dir, base+"-stats.csv"), limits)
	if k6 := n.Resource("k6"); k6 != nil {
		n.GeneratorPct = k6.CPUUsage()
	}
	n.FPM = readFPM(filepath.Join(dir, base+"-fpm.jsonl"), fpmMax)
	n.Queries, n.TotalQueries = readQueries(filepath.Join(dir, base+"-queries.tsv"))
	n.Plans = readPlans(filepath.Join(dir, base+"-planos.json"))
	n.AppRoutes = readAppRoutes(filepath.Join(dir, base+"-rotas-app.json"))
	n.Queues, n.FailedJobs, n.HasQueues = readQueues(filepath.Join(dir, base+"-filas.tsv"))
	n.Sessions = sessionUses(sessions)
	dbWaits, dbLog, stuck, appLog := roundDiagnosticsFiles(dir, base)
	n.PHP = readPHPLog(appLog)
	n.DBWaits = readDBWaits(dbWaits, dbLog)
	n.Stuck = readStuck(stuck)
	n.Collection = readCollection(filepath.Join(dir, base+"-coleta.json"))
	if n.PHP != nil && (len(n.PHP.Fatal) > 0 || len(n.PHP.Killed) > 0) {
		n.Status = LevelCritical
	}
	if b, err := os.ReadFile(filepath.Join(dir, base+"-container.txt")); err == nil {
		n.OOM = strings.Contains(string(b), "oom_killed=true")
		if m := reRestarts.FindStringSubmatch(string(b)); m != nil {
			n.Restarts, _ = strconv.Atoi(m[1])
		}
	}
	_, err = os.Stat(filepath.Join(dir, base+".html"))
	n.HasHTML = err == nil
	return n, nil
}

// evaluatePhases summarizes the sobrecarga phases. The level is judged by the phase
// before the overload (p95 and errors within targets, nobody dropped) and by the
// recovery: after the overload, p95 back to at most 1.5× before (or within the target),
// errors not above before (or the target) and nobody dropped. The overload itself is
// informative: twice the level is expected to hurt.
func evaluatePhases(n *LevelReport, phases map[string]*phaseAccum, targets Targets) {
	byName := map[string]*PhaseReport{}
	for _, name := range OverloadPhases {
		a := phases[name]
		if a == nil {
			continue
		}
		sort.Float64s(a.times)
		ph := PhaseReport{Name: name, Requests: len(a.times), P95: percentile(a.times, 0.95), Dropped: a.dropped}
		if len(a.times) > 0 {
			ph.ErrorsPct = float64(a.errors) / float64(len(a.times)) * 100
		}
		n.Phases = append(n.Phases, ph)
		byName[name] = &n.Phases[len(n.Phases)-1]
	}
	before, after := byName["antes"], byName["recuperacao"]
	if before == nil || after == nil {
		return
	}
	recovered := after.Dropped == 0 &&
		(after.P95 <= before.P95*1.5 || after.P95 <= targets.P95Ms) &&
		after.ErrorsPct <= max(before.ErrorsPct, targets.ErrorsPct)
	n.Recovered = &recovered
	beforeStatus := worstLevel(classifyP95(before.P95, targets), classifyErrors(before.ErrorsPct, targets))
	if before.Dropped > 0 {
		beforeStatus = LevelCritical
	}
	n.Status = beforeStatus
	if !recovered {
		n.Status = LevelCritical
	}
}

func bytesContains(b []byte, s string) bool { return strings.Contains(string(b[:min(len(b), 80)]), s) }

func percentile(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	i := int(math.Ceil(p*float64(len(sorted)))) - 1
	return sorted[min(max(i, 0), len(sorted)-1)]
}

func sortCounts(m map[string]int, limit int) []NameCount {
	var l []NameCount
	for k, v := range m {
		l = append(l, NameCount{k, v})
	}
	sort.Slice(l, func(i, j int) bool { return l[i].N > l[j].N })
	return l[:min(len(l), limit)]
}

var (
	reURL        = regexp.MustCompile(`^https?://[^/]+`)
	reNumSeg     = regexp.MustCompile(`/\d+(/|$)`)
	reUUIDSeg    = regexp.MustCompile(`/[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`)
	reWithMethod = regexp.MustCompile(`^([A-Z]+) (.*)$`)
)

// endpointName groups requests for the same screen: uses the scenario's "name" tag
// (or URL when there is no tag), stripping domain and query, replacing numeric IDs and
// UUIDs with {id} and {uuid}. Free-form names ("fluxo de login") stay as-is.
func endpointName(tags map[string]string) string {
	name := tags["name"]
	if name == "" {
		name = tags["url"]
	}
	method := tags["method"]
	if m := reWithMethod.FindStringSubmatch(name); m != nil {
		method, name = m[1], m[2]
	}
	if strings.HasPrefix(name, "http") {
		name = reURL.ReplaceAllString(name, "")
		if name == "" {
			name = "/"
		}
	}
	if !strings.HasPrefix(name, "/") {
		return strings.TrimSpace(method + " " + name)
	}
	name, _, _ = strings.Cut(name, "?")
	name = reUUIDSeg.ReplaceAllString(name, "/{uuid}")
	for reNumSeg.MatchString(name) {
		name = reNumSeg.ReplaceAllString(name, "/{id}$1")
	}
	return method + " " + name
}

func readResources(file string, limits map[string][2]float64) []Resource {
	f, err := os.Open(file)
	if err != nil {
		return nil
	}
	defer f.Close()
	type accum struct {
		sum, max, mem float64
		n             int
	}
	byService := map[string]*accum{}
	s := bufio.NewScanner(f)
	s.Scan()
	for s.Scan() {
		c := strings.Split(s.Text(), ",")
		if len(c) != 4 {
			continue
		}
		cpu, _ := strconv.ParseFloat(c[2], 64)
		a := byService[c[1]]
		if a == nil {
			a = &accum{}
			byService[c[1]] = a
		}
		a.sum += cpu
		a.n++
		a.max = max(a.max, cpu)
		a.mem = max(a.mem, parseMemBytes(c[3]))
	}
	// app and web, then workers and scheduler, then DB, Redis and the generator.
	weight := map[string]int{"app": 0, "web": 1, "agendador": 3, "db": 4, "redis": 5, "k6": 6}
	order := make([]string, 0, len(byService))
	for sv := range byService {
		order = append(order, sv)
	}
	sort.Slice(order, func(i, j int) bool {
		pi, ok := weight[order[i]]
		if !ok {
			pi = 2
		}
		pj, ok := weight[order[j]]
		if !ok {
			pj = 2
		}
		if pi != pj {
			return pi < pj
		}
		return order[i] < order[j]
	})
	var list []Resource
	for _, sv := range order {
		if a := byService[sv]; a != nil {
			lim := limits[sv]
			list = append(list, Resource{Service: sv, CPUAvg: a.sum / float64(a.n), CPUMax: a.max, CPULimit: lim[0], MemMax: a.mem, MemLimit: lim[1]})
		}
	}
	return list
}

var (
	reMem      = regexp.MustCompile(`^([\d.]+)\s*([KMGT]?i?B)$`)
	reRestarts = regexp.MustCompile(`restarts=(\d+)`)
)

func parseMemBytes(s string) float64 {
	m := reMem.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return 0
	}
	n, _ := strconv.ParseFloat(m[1], 64)
	mult := map[string]float64{"B": 1, "KiB": 1 << 10, "MiB": 1 << 20, "GiB": 1 << 30, "TiB": 1 << 40, "kB": 1e3, "KB": 1e3, "MB": 1e6, "GB": 1e9}
	return n * mult[m[2]]
}

// readFPM summarizes PHP-FPM status samples; processes is the configured pm.max_children.
func readFPM(file string, processes int) *FPMReport {
	f, err := os.Open(file)
	if err != nil {
		return nil
	}
	defer f.Close()
	r := FPMReport{Processes: processes}
	first, last := -1, 0
	s := bufio.NewScanner(f)
	// With ?full each line lists every process.
	s.Buffer(make([]byte, 64<<10), 4<<20)
	for s.Scan() {
		var st map[string]any
		if json.Unmarshal(s.Bytes(), &st) != nil {
			continue
		}
		num := func(k string) int { v, _ := st[k].(float64); return int(v) }
		r.ActiveMax = max(r.ActiveMax, num("active processes"))
		r.QueueMax = max(r.QueueMax, num("listen queue"))
		if first < 0 {
			first = num("max children reached")
		}
		last = num("max children reached")
		// A running process reports 0 until its request ends: the sum is an estimate.
		procs, _ := st["processes"].([]any)
		sum := 0.0
		for _, p := range procs {
			proc, _ := p.(map[string]any)
			mem, _ := proc["last request memory"].(float64)
			r.ReqMemMax = max(r.ReqMemMax, mem)
			sum += mem
		}
		r.MemSumMax = max(r.MemSumMax, sum)
	}
	if first < 0 {
		return nil
	}
	r.Exhausted = last - first
	return &r
}

func readQueues(file string) ([]NameCount, int, bool) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, 0, false
	}
	var queues []NameCount
	failed := 0
	for _, l := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(l, "# falhos=") {
			failed, _ = strconv.Atoi(strings.TrimPrefix(l, "# falhos="))
			continue
		}
		c := strings.Split(l, "\t")
		if len(c) != 2 || c[0] == "fila" {
			continue
		}
		n, _ := strconv.Atoi(strings.TrimSpace(c[1]))
		queues = append(queues, NameCount{c[0], n})
	}
	sort.Slice(queues, func(i, j int) bool { return queues[i].N > queues[j].N })
	return queues, failed, true
}

func readQueries(file string) ([]queryGroup, int) {
	f, err := os.Open(file)
	if err != nil {
		return nil, 0
	}
	defer f.Close()
	var list []queryGroup
	total := 0
	s := bufio.NewScanner(f)
	s.Buffer(make([]byte, 64<<10), 1<<20)
	for s.Scan() {
		t := s.Text()
		if strings.HasPrefix(t, "# total=") {
			total, _ = strconv.Atoi(strings.TrimPrefix(t, "# total="))
			continue
		}
		c := strings.SplitN(t, "\t", 5)
		if len(c) != 5 || c[0] == "total_s" {
			continue
		}
		g := queryGroup{Query: c[4]}
		g.TotalSec, _ = strconv.ParseFloat(c[0], 64)
		g.Executions, _ = strconv.Atoi(c[1])
		rpe, _ := strconv.ParseInt(c[3], 10, 64)
		g.Rows = rpe * int64(g.Executions)
		list = append(list, g)
	}
	return list, total
}

func (g queryGroup) AvgMs() float64 {
	if g.Executions == 0 {
		return 0
	}
	return g.TotalSec / float64(g.Executions) * 1000
}

func (g queryGroup) RowsPerExec() int64 {
	if g.Executions == 0 {
		return 0
	}
	return g.Rows / int64(g.Executions)
}

// Classification against targets: up to target is ok; up to 2× (p95) or 5× (errors) is warning.

func classifyP95(v float64, m Targets) string {
	switch {
	case v <= m.P95Ms:
		return LevelOK
	case v <= 2*m.P95Ms:
		return LevelWarning
	}
	return LevelCritical
}

func classifyErrors(v float64, m Targets) string {
	switch {
	case v <= m.ErrorsPct:
		return LevelOK
	case v <= max(5*m.ErrorsPct, 5):
		return LevelWarning
	}
	return LevelCritical
}

func classifyChecks(v float64, m Targets) string {
	switch {
	case v >= m.ChecksPct:
		return LevelOK
	case v >= m.ChecksPct-5:
		return LevelWarning
	}
	return LevelCritical
}

var levelWeight = map[string]int{LevelOK: 0, LevelInfo: 0, LevelWarning: 1, LevelCritical: 2}

func worstLevel(levels ...string) string {
	r := LevelOK
	for _, n := range levels {
		if levelWeight[n] > levelWeight[r] {
			r = n
		}
	}
	return r
}

func plural(n int, singular, pluralForm string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, singular)
	}
	return fmt.Sprintf("%d %s", n, pluralForm)
}

// evaluate builds the verdict and findings, from most severe to informational.
func evaluate(r *Report) {
	m := r.Targets
	var findings []Finding
	add := func(level, title, detail, suggestion string) {
		findings = append(findings, Finding{level, title, detail, suggestion})
	}

	// Levels are users at the same time or, in the chegadas profile, people per minute.
	arrivals := r.Profile == ProfileArrivals
	level := func(n int) string {
		if arrivals {
			return fmt.Sprintf("%d pessoas/min", n)
		}
		return plural(n, "usuário", "usuários")
	}

	// Verdict: the scenario with lowest capacity rules.
	allOK := true
	lowest := (*ScenarioReport)(nil)
	for _, c := range r.Scenarios {
		if c.Capacity != c.Levels[len(c.Levels)-1].VUs {
			allOK = false
			if lowest == nil || c.Capacity < lowest.Capacity {
				lowest = c
			}
		}
	}
	maxVUs := 0
	for _, c := range r.Scenarios {
		maxVUs = max(maxVUs, c.Levels[len(c.Levels)-1].VUs)
	}
	switch {
	case allOK && arrivals:
		peak := r.Scenarios[0].Levels[len(r.Scenarios[0].Levels)-1]
		r.Verdict = Verdict{LevelOK, fmt.Sprintf("Capacidade: %d pessoas/min atendidas com tempo bom", maxVUs),
			fmt.Sprintf("Todos os níveis testados ficaram dentro das metas (%s), sem pessoas sem atendimento. É o maior nível testado: a capacidade pode ser maior. Com %s, p95 de %s e %s de erros.",
				targetsText(m), level(peak.VUs), fmtMs(peak.P95), fmtPct(peak.ErrorsPct))}
	case allOK:
		peak := r.Scenarios[0].Levels[len(r.Scenarios[0].Levels)-1]
		r.Verdict = Verdict{LevelOK, fmt.Sprintf("Atende às metas até %s", plural(maxVUs, "usuário simultâneo", "usuários simultâneos")),
			fmt.Sprintf("Todos os níveis testados ficaram dentro das metas (%s). Com %d usuários, p95 de %s e %s de erros.",
				targetsText(m), peak.VUs, fmtMs(peak.P95), fmtPct(peak.ErrorsPct))}
	default:
		failed := (*LevelReport)(nil)
		for _, n := range lowest.Levels {
			if n.Status != LevelOK {
				failed = n
				break
			}
		}
		reasons := strings.Join(failureReasons(failed, m), "; ")
		switch {
		case lowest.Capacity == 0 && arrivals:
			r.Verdict = Verdict{LevelCritical, fmt.Sprintf("Nenhum nível atendido com tempo bom: já com %s", level(failed.VUs)),
				fmt.Sprintf("Com %s: %s.", level(failed.VUs), reasons)}
		case lowest.Capacity == 0:
			r.Verdict = Verdict{LevelCritical, fmt.Sprintf("Abaixo das metas já com %s", level(failed.VUs)),
				fmt.Sprintf("No cenário %s, com %s: %s.", lowest.Name, level(failed.VUs), reasons)}
		case arrivals:
			r.Verdict = Verdict{LevelWarning, fmt.Sprintf("Capacidade: %d pessoas/min atendidas com tempo bom", lowest.Capacity),
				fmt.Sprintf("A partir de %s: %s.", level(failed.VUs), reasons)}
		default:
			r.Verdict = Verdict{LevelWarning, fmt.Sprintf("Atende às metas até %s", plural(lowest.Capacity, "usuário simultâneo", "usuários simultâneos")),
				fmt.Sprintf("No cenário %s, a partir de %s: %s.", lowest.Name, level(failed.VUs), reasons)}
		}
	}

	for _, c := range r.Scenarios {
		top := c.Levels[len(c.Levels)-1]
		prefix := ""
		if len(r.Scenarios) > 1 {
			prefix = c.Name + ": "
		}

		// Endpoints above target at the highest level.
		var slow []string
		for _, ep := range top.Endpoints {
			target := m.P95Ms
			if g := m.group(ep.Name); g >= 0 {
				target = m.Groups[g].P95Ms
			}
			if ep.P95 > target && len(slow) < 5 {
				slow = append(slow, fmt.Sprintf("%s (p95 %s)", ep.Name, fmtMs(ep.P95)))
			}
		}
		if len(slow) > 0 {
			add(worstLevel(top.StatusP95, LevelWarning), prefix+"Telas acima da meta de tempo com "+level(top.VUs),
				strings.Join(slow, ", ")+".",
				"Veja as queries mais pesadas abaixo e o relatório do k6 de cada nível. Lentidão que cresce com o número de usuários costuma ser CPU ou banco; lentidão já com 1 usuário é o próprio código (consultas, N+1, processamento).")
		}

		// Errors per endpoint, with HTTP status codes.
		for _, n := range c.Levels {
			var withError []string
			hints := map[string]bool{}
			for _, ep := range n.Endpoints {
				if ep.Errors == 0 {
					continue
				}
				var codes []string
				for _, cd := range ep.Codes {
					codes = append(codes, fmt.Sprintf("%s ×%d", cd.Name, cd.N))
					hints[cd.Name] = true
				}
				withError = append(withError, fmt.Sprintf("%s: %s", ep.Name, strings.Join(codes, ", ")))
			}
			if len(withError) == 0 {
				continue
			}
			add(worstLevel(n.StatusErrors, LevelWarning), fmt.Sprintf("%sRespostas com erro com %s (%s das requisições)", prefix, level(n.VUs), fmtPct(n.ErrorsPct)),
				strings.Join(withError[:min(len(withError), 6)], "; ")+".", errorHint(hints))
			break // the first level with errors is enough; the rest are in the table
		}

		if n := firstLevel(c, func(n *LevelReport) bool { return n.HasChecks && n.StatusChecks != LevelOK }); n != nil {
			var names []string
			for _, cf := range n.FailedChecks {
				names = append(names, fmt.Sprintf("\"%s\" ×%d", cf.Name, cf.N))
			}
			add(n.StatusChecks, fmt.Sprintf("%sVerificações do cenário falhando com %s (%s ok)", prefix, level(n.VUs), fmtPct(n.ChecksPct)),
				strings.Join(names, ", ")+".", "As verificações (check) confirmam que o fluxo funcionou, como \"login entrou\". Falhas indicam fluxo quebrado sob carga, mesmo com HTTP 200.")
		}

		// Resources.
		if n := firstLevel(c, func(n *LevelReport) bool { rc := n.Resource("app"); return rc != nil && rc.CPUUsage() >= 85 }); n != nil {
			rc := n.Resource("app")
			add(LevelWarning, fmt.Sprintf("%sCPU da aplicação no limite a partir de %s", prefix, level(n.VUs)),
				fmt.Sprintf("Uso médio de %.0f%% do limite (%s de %s núcleo). O gargalo é processamento PHP.", rc.CPUUsage(), fmtNum(rc.CPUAvg/100, 2), fmtNum(rc.CPULimit/100, 1)),
				"Procure trabalho repetido por requisição (consultas, cálculos, montagem de views) que possa ir para cache; confira o OPcache. Mais CPU em produção também resolve, mas custa.")
		}
		if n := firstLevel(c, func(n *LevelReport) bool { rc := n.Resource("db"); return rc != nil && rc.CPUUsage() >= 85 }); n != nil {
			rc := n.Resource("db")
			add(LevelWarning, fmt.Sprintf("%sCPU do banco no limite a partir de %s", prefix, level(n.VUs)),
				fmt.Sprintf("Uso médio de %.0f%% do limite do banco.", rc.CPUUsage()),
				"O gargalo é o banco: veja as queries que mais somam tempo e as que leem muitas linhas (índices).")
		}
		for _, sv := range []string{"app", "db"} {
			if n := firstLevel(c, func(n *LevelReport) bool { rc := n.Resource(sv); return rc != nil && rc.MemUsage() >= 90 }); n != nil {
				rc := n.Resource(sv)
				detail := fmt.Sprintf("Pico de %s de %s.", fmtBytes(rc.MemMax), fmtBytes(rc.MemLimit))
				if sv == "app" && n.FPM != nil && n.FPM.ReqMemMax > 0 {
					detail += fmt.Sprintf(" No PHP-FPM, a maior requisição usou %s e a soma estimada dos %d processos chegou a %s.",
						fmtBytes(n.FPM.ReqMemMax), n.FPM.Processes, fmtBytes(n.FPM.MemSumMax))
				}
				add(LevelWarning, fmt.Sprintf("%sMemória do %s quase no limite com %s", prefix, serviceDisplayName(sv), level(n.VUs)),
					detail,
					"Perto do limite o container pode ser morto (OOM). Reduza consumo por requisição (coleções grandes em memória) ou os processos PHP-FPM.")
			}
		}
		if n := firstLevel(c, func(n *LevelReport) bool { return n.OOM || n.Restarts > 0 }); n != nil {
			add(LevelCritical, fmt.Sprintf("%sA aplicação caiu com %s", prefix, level(n.VUs)),
				fmt.Sprintf("Morta por falta de memória: %v; reinícios: %d.", n.OOM, n.Restarts),
				"Veja o log da aplicação. Falta de memória com muitos usuários: menos processos PHP-FPM ou mais memória.")
		}
		// Truly exhausted: hit the process limit, not just a momentary queue.
		if n := firstLevel(c, func(n *LevelReport) bool {
			return n.FPM != nil && (n.FPM.Exhausted > 0 || n.FPM.ActiveMax >= n.FPM.Processes && n.FPM.QueueMax > 0)
		}); n != nil {
			// The average includes the idle ramp-up and drain: a CPU that peaked at its limit has no slack.
			var sug string
			switch cpu := n.Resource("app"); {
			case cpu == nil || cpu.CPULimit == 0:
				sug = "Sem a medição de CPU do container da aplicação não dá para dizer se há folga: confira a CPU antes de aumentar os processos PHP-FPM (pm.max_children)."
			case cpu.CPUUsage() >= 75:
				sug = fmt.Sprintf("A CPU também está no limite (média de %.0f%% do limite): mais processos não ajudam. O caminho é reduzir o custo de cada requisição ou dar mais CPU.", cpu.CPUUsage())
			case cpu.CPUPeak() >= 90:
				sug = fmt.Sprintf("A CPU média foi de %.0f%% do limite, mas chegou a %.0f%% no pico: a média inclui os momentos ociosos da entrada e do encerramento. Com todos os processos ocupados disputando o mesmo limite, mais processos tendem a não ajudar; o caminho é reduzir o custo de cada requisição ou dar mais CPU.", cpu.CPUUsage(), cpu.CPUPeak())
			default:
				sug = fmt.Sprintf("A CPU tem folga (média de %.0f%% e pico de %.0f%% do limite): aumentar os processos PHP-FPM (pm.max_children) em produção deve atender mais usuários ao mesmo tempo.", cpu.CPUUsage(), cpu.CPUPeak())
			}
			add(LevelWarning, fmt.Sprintf("%sProcessos PHP-FPM esgotados com %s", prefix, level(n.VUs)),
				fmt.Sprintf("Os %d processos ficaram ocupados e requisições esperaram na fila (até %d esperando).", n.FPM.Processes, n.FPM.QueueMax), sug)
		}

		// Database: slow queries, missing indexes and N+1, at the highest level.
		rowLimit := int64(10000)
		for _, q := range top.Queries {
			switch {
			case q.AvgMs() >= 100:
				add(LevelWarning, prefix+"Consulta lenta no banco",
					fmt.Sprintf("Média de %s em %d execuções: %s", fmtMs(q.AvgMs()), q.Executions, truncate(q.Query, 220)),
					"Veja o plano com EXPLAIN; costuma faltar índice ou a consulta traz dados demais.")
			case isMySQL(r.DB) && q.RowsPerExec() >= rowLimit:
				add(LevelWarning, prefix+"Consulta lê muitas linhas para responder",
					fmt.Sprintf("%d linhas lidas por execução (%d execuções): %s", q.RowsPerExec(), q.Executions, truncate(q.Query, 220)),
					"Provável índice faltando nas colunas do WHERE/ORDER BY. Com mais dados em produção, fica mais lenta.")
			}
		}
		if qpr := top.QueriesPerReq(); qpr >= 30 {
			detail := "Sinal típico de N+1: um relacionamento carregado dentro de um laço."
			if len(top.AppRoutes) > 0 {
				// The routes may come ordered by CPU: look for the one with the most queries.
				r := top.AppRoutes[0]
				for _, rt := range top.AppRoutes[1:] {
					if rt.QueriesAvg*float64(rt.Requests) > r.QueriesAvg*float64(r.Requests) {
						r = rt
					}
				}
				detail += fmt.Sprintf(" A rota que mais soma consultas é %s: %.0f por requisição em média, até %d.", r.Route, r.QueriesAvg, r.QueriesMax)
			}
			add(LevelWarning, fmt.Sprintf("%sMuitas queries por requisição (%.0f em média)", prefix, qpr), detail,
				"Use eager loading (with()) nas listagens e confira com o Laravel Debugbar ou Model::preventLazyLoading() em desenvolvimento.")
		}

		// Queues: backlogged jobs, queue without worker and failed jobs.
		for _, n := range c.Levels {
			var noWorker, backlogged []string
			for _, f := range n.Queues {
				if !slices.Contains(r.WorkerQueues, f.Name) {
					noWorker = append(noWorker, fmt.Sprintf("%s (%d)", f.Name, f.N))
				} else if f.N > 0 {
					backlogged = append(backlogged, fmt.Sprintf("%s: %d", f.Name, f.N))
				}
			}
			if len(noWorker) > 0 {
				add(LevelCritical, prefix+"Jobs em fila que nenhum worker consome",
					fmt.Sprintf("Com %s, ficaram jobs em %s. Eles nunca são processados.", level(n.VUs), strings.Join(noWorker, ", ")),
					"Inclua essa fila em algum worker (campo Workers da fila) ou confira o roteamento das filas na aplicação.")
				break
			}
			if len(backlogged) > 0 && n.VUs == c.Levels[len(c.Levels)-1].VUs {
				add(LevelWarning, fmt.Sprintf("%sJobs acumulados nas filas com %s", prefix, level(n.VUs)),
					"Pendentes ao fim da rodada: "+strings.Join(backlogged, ", ")+". Os workers não acompanharam o ritmo em que os jobs foram criados.",
					"Em produção isso vira atraso (e-mails e PDFs demorando). Aumente os workers dessas filas, dê mais CPU a eles ou reduza o custo de cada job.")
			}
		}
		if n := firstLevel(c, func(n *LevelReport) bool { return n.FailedJobs > 0 }); n != nil {
			add(LevelWarning, fmt.Sprintf("%sJobs com falha a partir de %s", prefix, level(n.VUs)),
				fmt.Sprintf("%d job(s) foram para failed_jobs.", n.FailedJobs), "Veja o log da aplicação e dos workers no fim da página.")
		}

		// Scalability: throughput stopped growing while latency climbed.
		for i := 1; i < len(c.Levels); i++ {
			a, b := c.Levels[i-1], c.Levels[i]
			if float64(b.VUs)/float64(a.VUs) >= 1.5 && a.ReqPerSec > 0 && b.ReqPerSec < a.ReqPerSec*1.15 && b.P95 > a.P95*1.5 {
				add(LevelInfo, fmt.Sprintf("%sVazão máxima de ~%.0f req/s", prefix, max(a.ReqPerSec, b.ReqPerSec)),
					fmt.Sprintf("De %s para %s a vazão quase não cresceu (%s → %s req/s) e o p95 subiu de %s para %s: o ambiente chegou na capacidade máxima.",
						level(a.VUs), level(b.VUs), fmtNum(a.ReqPerSec, 1), fmtNum(b.ReqPerSec, 1), fmtMs(a.P95), fmtMs(b.P95)), "")
				break
			}
		}

		if n := firstLevel(c, func(n *LevelReport) bool { return n.GeneratorPct >= 80 }); n != nil {
			add(LevelWarning, "O gerador de carga ficou sobrecarregado",
				fmt.Sprintf("O k6 usou em média %.0f%% dos núcleos reservados a ele com %s. Os tempos medidos podem estar inflados pelo próprio gerador.", n.GeneratorPct, level(n.VUs)),
				"Reduza o número de usuários ou reserve mais núcleos para o k6 (cpus_gerador no lab.json).")
		}
		// People per minute: arrivals k6 could not even start.
		if n := firstLevel(c, func(n *LevelReport) bool { return n.Dropped > 0 }); n != nil {
			add(LevelCritical, fmt.Sprintf("%sPessoas sem atendimento com %s", prefix, level(n.VUs)),
				fmt.Sprintf("%s chegaram e não começaram a jornada: as jornadas em andamento demoraram tanto que não sobrou usuário livre no gerador (até %d por fluxo, o suficiente para jornadas de %s no ritmo do nível).",
					plural(n.Dropped, "pessoa", "pessoas"), arrivalMaxVUsPerFlow, fmtMs(arrivalMaxJourneySec*1000)),
				"Em produção são pessoas esperando ou desistindo. Veja os endpoints mais lentos desse nível e os recursos (CPU, processos PHP) para achar o que segurou as jornadas.")
		}
		if m.MaxMs > 0 {
			if n := firstLevel(c, func(n *LevelReport) bool { return n.StatusMax != "" && n.StatusMax != LevelOK }); n != nil {
				add(n.StatusMax, fmt.Sprintf("%sAcesso acima do tempo máximo com %s", prefix, level(n.VUs)),
					fmt.Sprintf("O acesso mais lento levou %s; a meta é nenhum acima de %s.", fmtMs(n.Max), fmtMs(m.MaxMs)),
					"Veja a coluna Máximo dos endpoints desse nível: costuma ser upload, relatório ou uma integração externa lenta segurando o atendimento.")
			}
		}
		for gi, g := range m.Groups {
			if n := firstLevel(c, func(n *LevelReport) bool {
				return gi < len(n.Groups) && n.Groups[gi].Status != LevelOK && n.Groups[gi].Status != LevelInfo
			}); n != nil {
				gr := n.Groups[gi]
				add(gr.Status, fmt.Sprintf("%s%s acima da meta com %s", prefix, g.Name, level(n.VUs)),
					fmt.Sprintf("p95 de %s nas requisições que começam com \"%s\" (meta %s, %d requisições).", fmtMs(gr.P95), g.Prefix, fmtMs(g.P95Ms), gr.Requests), "")
			}
			if gi < len(top.Groups) && top.Groups[gi].Requests == 0 {
				add(LevelInfo, fmt.Sprintf("%sMeta \"%s\" sem requisições", prefix, g.Name),
					fmt.Sprintf("Nenhuma requisição tem nome começando com \"%s\": a meta não foi avaliada.", g.Prefix),
					"Confira o prefixo com os nomes da tabela de endpoints (método e caminho, ex.: POST /inscricao).")
			}
		}
		for _, n := range c.Levels {
			if n.Recovered == nil {
				continue
			}
			var parts []string
			for _, ph := range n.Phases {
				parts = append(parts, fmt.Sprintf("%s: p95 %s, %s de erros, %d sem atendimento", phaseNames[ph.Name], fmtMs(ph.P95), fmtPct(ph.ErrorsPct), ph.Dropped))
			}
			if *n.Recovered {
				add(LevelInfo, fmt.Sprintf("%sSobrecarga com o dobro de %s: voltou ao normal", prefix, level(n.VUs)), strings.Join(parts, "; ")+".", "")
			} else {
				add(LevelCritical, fmt.Sprintf("%sSobrecarga com o dobro de %s: não se recuperou", prefix, level(n.VUs)), strings.Join(parts, "; ")+".",
					"Depois do pico o sistema continuou lento ou com erros: filas, conexões ou processos presos. Veja os workers, o banco e o log da aplicação.")
			}
		}
		if !top.HasChecks {
			add(LevelInfo, prefix+"O cenário não usa verificações (check)",
				"Só os erros HTTP foram avaliados. Uma página de erro com status 200 passaria despercebida.",
				"Use as funções do lab.js (abrir, enviar, entrar), que já verificam, ou check() do k6.")
		}
	}
	findings = append(findings, diagnosticFindings(r, level)...)

	sort.SliceStable(findings, func(i, j int) bool {
		order := map[string]int{LevelCritical: 0, LevelWarning: 1, LevelInfo: 2}
		return order[findings[i].Level] < order[findings[j].Level]
	})
	r.Findings = findings
}

func firstLevel(c *ScenarioReport, f func(*LevelReport) bool) *LevelReport {
	for _, n := range c.Levels {
		if f(n) {
			return n
		}
	}
	return nil
}

// phaseNames are the sobrecarga phases shown to the user.
var phaseNames = map[string]string{"antes": "antes", "sobrecarga": "sobrecarga", "recuperacao": "depois"}

// targetsText describes the targets ("tempo bom") in a sentence.
func targetsText(m Targets) string {
	parts := []string{"p95 ≤ " + fmtMs(m.P95Ms)}
	if len(m.Groups) > 0 {
		parts[0] += " nos demais acessos"
		for _, g := range m.Groups {
			parts = append(parts, fmt.Sprintf("%s: p95 ≤ %s", g.Name, fmtMs(g.P95Ms)))
		}
	}
	if m.MaxMs > 0 {
		parts = append(parts, "nenhum acesso acima de "+fmtMs(m.MaxMs))
	}
	return strings.Join(append(parts, "erros ≤ "+fmtPct(m.ErrorsPct)), ", ")
}

func failureReasons(n *LevelReport, m Targets) []string {
	var reasons []string
	if n.PHP != nil && len(n.PHP.Fatal) > 0 {
		reasons = append(reasons, "erro fatal do PHP durante a rodada")
	}
	if n.PHP != nil && len(n.PHP.Killed) > 0 {
		reasons = append(reasons, "processo PHP encerrado durante a rodada")
	}
	if n.Recovered != nil {
		// sobrecarga: judged by the phase before the overload and by the recovery.
		for _, ph := range n.Phases {
			if ph.Name != "antes" {
				continue
			}
			if classifyP95(ph.P95, m) != LevelOK {
				reasons = append(reasons, fmt.Sprintf("antes da sobrecarga, p95 de %s (meta %s)", fmtMs(ph.P95), fmtMs(m.P95Ms)))
			}
			if classifyErrors(ph.ErrorsPct, m) != LevelOK {
				reasons = append(reasons, fmt.Sprintf("antes da sobrecarga, %s de erros (meta %s)", fmtPct(ph.ErrorsPct), fmtPct(m.ErrorsPct)))
			}
			if ph.Dropped > 0 {
				reasons = append(reasons, "antes da sobrecarga, "+plural(ph.Dropped, "pessoa sem atendimento", "pessoas sem atendimento"))
			}
		}
		if !*n.Recovered {
			reasons = append(reasons, "não voltou ao normal depois da sobrecarga")
		}
		return reasons
	}
	if n.StatusP95 != LevelOK && len(m.Groups) > 0 {
		reasons = append(reasons, fmt.Sprintf("p95 de %s nos demais acessos (meta %s)", fmtMs(n.P95Rest), fmtMs(m.P95Ms)))
	} else if n.StatusP95 != LevelOK {
		reasons = append(reasons, fmt.Sprintf("p95 de %s (meta %s)", fmtMs(n.P95), fmtMs(m.P95Ms)))
	}
	for _, g := range n.Groups {
		if g.Status != LevelOK && g.Status != LevelInfo {
			reasons = append(reasons, fmt.Sprintf("%s com p95 de %s (meta %s)", g.Name, fmtMs(g.P95), fmtMs(g.TargetMs)))
		}
	}
	if n.StatusMax != "" && n.StatusMax != LevelOK {
		reasons = append(reasons, fmt.Sprintf("acesso mais lento em %s (máximo %s)", fmtMs(n.Max), fmtMs(m.MaxMs)))
	}
	if n.Dropped > 0 {
		reasons = append(reasons, plural(n.Dropped, "pessoa sem atendimento", "pessoas sem atendimento"))
	}
	if n.StatusErrors != LevelOK {
		reasons = append(reasons, fmt.Sprintf("%s de erros (meta %s)", fmtPct(n.ErrorsPct), fmtPct(m.ErrorsPct)))
	}
	if n.StatusChecks != LevelOK {
		reasons = append(reasons, fmt.Sprintf("%s das verificações ok (meta %s)", fmtPct(n.ChecksPct), fmtPct(m.ChecksPct)))
	}
	return reasons
}

func errorHint(codes map[string]bool) string {
	var d []string
	if codes["500"] || codes["502"] || codes["503"] {
		d = append(d, "5xx é erro no servidor: veja o log da aplicação no fim da página")
	}
	if codes["419"] {
		d = append(d, "419 é token CSRF inválido ou sessão perdida: o cenário precisa enviar o _token da página (as funções do lab.js fazem isso). Se quase tudo deu 419, o cookie de sessão está sendo descartado: confira SESSION_DOMAIN e cookies Secure (o ambiente padrão usa HTTPS; com o Dockerfile do projeto, marque HTTPS se a aplicação exigir)")
	}
	if codes["429"] {
		d = append(d, "429 é o limite de requisições do Laravel (throttle): em produção cada usuário tem seu IP, aqui todos saem do mesmo; considere aumentar o limite no laboratório")
	}
	if codes["404"] {
		d = append(d, "404 é rota ou registro inexistente: confira as URLs do cenário e os dados do seeder")
	}
	if codes["403"] || codes["401"] {
		d = append(d, "401/403 é falta de permissão: o usuário do cenário pode não ter acesso")
	}
	if codes["sem resposta"] {
		d = append(d, "sem resposta é tempo esgotado ou conexão recusada: o servidor não deu conta")
	}
	if len(d) == 0 {
		return "Veja o log da aplicação no fim da página."
	}
	return strings.Join(d, ". ") + "."
}

func serviceDisplayName(s string) string {
	if n, ok := map[string]string{"app": "PHP (aplicação)", "db": "banco", "web": "nginx", "worker": "worker da fila",
		"agendador": "agendador (schedule:work)", "redis": "Redis", "k6": "gerador (k6)"}[s]; ok {
		return n
	}
	if strings.HasPrefix(s, "worker-") {
		// worker-1-pdfs → worker pdfs
		parts := strings.SplitN(s, "-", 3)
		return "worker " + parts[len(parts)-1]
	}
	return s
}

// fmtNum formats with a decimal comma, without trailing zeros ("0,5", "12,7", "2").
func fmtNum(v float64, decimals int) string {
	t := strconv.FormatFloat(v, 'f', decimals, 64)
	if strings.Contains(t, ".") {
		t = strings.TrimRight(strings.TrimRight(t, "0"), ".")
	}
	return strings.Replace(t, ".", ",", 1)
}

func fmtMs(v float64) string {
	if v >= 1000 && math.Mod(v, 1000) == 0 {
		return fmt.Sprintf("%.0f s", v/1000)
	}
	if v >= 1000 {
		return strings.Replace(fmt.Sprintf("%.2f s", v/1000), ".", ",", 1)
	}
	return fmt.Sprintf("%.0f ms", v)
}

func fmtPct(v float64) string {
	if v == math.Trunc(v) {
		return fmt.Sprintf("%.0f%%", v)
	}
	return strings.Replace(fmt.Sprintf("%.1f%%", v), ".", ",", 1)
}

func fmtBytes(v float64) string {
	switch {
	case v >= 1<<30:
		return strings.Replace(fmt.Sprintf("%.1f GB", v/(1<<30)), ".", ",", 1)
	case v >= 1<<20:
		return fmt.Sprintf("%.0f MB", v/(1<<20))
	}
	return fmt.Sprintf("%.0f KB", v/(1<<10))
}
