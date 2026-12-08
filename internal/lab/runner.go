package lab

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	StatusQueued   = "na_fila"
	StatusRunning  = "executando"
	StatusDone     = "concluida"
	StatusFailed   = "falhou"
	StatusCanceled = "cancelada"
	StatusStopped  = "interrompida"
)

// StepStatus is the progress of one step. At most one step of a run is running.
type StepStatus string

const (
	StepPending StepStatus = "pendente"
	StepRunning StepStatus = "rodando"
	StepOK      StepStatus = "ok"
	StepFailed  StepStatus = "erro"
)

// Fixed steps come first; then one step per scenario and level, and the report last.
const (
	stepBuild = iota
	stepEnvironment
	stepDatabase
	stepFirstRound
)

// Targets define whether the result is good. Defaults follow common web system
// benchmarks: p95 up to 500 ms, up to 1% errors and 99% checks ok.
type Targets struct {
	P95Ms     float64 `json:"p95_ms"`
	ErrorsPct float64 `json:"erros_pct"`
	ChecksPct float64 `json:"checks_pct"`
	// No request above this time (ms); 0: no limit (runs before this target existed).
	MaxMs float64 `json:"max_ms,omitempty"`
	// Targets of their own for kinds of access (form steps, uploads...); the general
	// p95 target then applies to the requests outside every group.
	Groups []TargetGroup `json:"grupos,omitempty"`
	// Real peak informed by the team ("300 logins/min às 8h"): context for the report and
	// the agent, not evaluated.
	ProductionPeak string `json:"pico_producao,omitempty"`
}

// TargetGroup is a p95 target for the requests whose name (k6 "name" tag, as in the
// report: "POST /inscricao/{id}") starts with Prefix.
type TargetGroup struct {
	Name   string  `json:"nome"`
	Prefix string  `json:"prefixo"`
	P95Ms  float64 `json:"p95_ms"`
}

// group returns the index of the first group that matches the endpoint name (-1: none).
func (t Targets) group(endpoint string) int {
	for i, g := range t.Groups {
		if strings.HasPrefix(endpoint, g.Prefix) {
			return i
		}
	}
	return -1
}

var defaultTargets = Targets{P95Ms: 500, ErrorsPct: 1, ChecksPct: 99}

// Load profiles: how the levels become k6 runs.
const (
	ProfileStairs = "escada"      // each scenario alone, one round per level (default)
	ProfileMixed  = "misto"       // all scenarios at the same time in each round, users split by weight
	ProfileSpike  = "pico"        // like escada, with a sudden surge to the level in the middle of the round
	ProfileSoak   = "resistencia" // like escada, with a single long level
	// Open model: levels are people arriving per minute; every k6 iteration is one
	// person's whole journey, all flows at the same time with the rate split by weight.
	ProfileArrivals = "chegadas"
)

// Profiles lists the valid load profiles.
var Profiles = []string{ProfileStairs, ProfileMixed, ProfileSpike, ProfileSoak, ProfileArrivals}

// ProfileNames are the profile names shown to the user.
var ProfileNames = map[string]string{
	ProfileStairs: "escada", ProfileMixed: "misto", ProfileSpike: "pico", ProfileSoak: "resistência",
	ProfileArrivals: "pessoas por minuto",
}

// Situations of the chegadas profile: how the arrival rate behaves in each round.
const (
	SituationNormal   = "normal"     // ramp-up, then the level for the whole round
	SituationOpening  = "abertura"   // base of spikeBasePct, sudden jump to the level, hold
	SituationOverload = "sobrecarga" // level, 2× level, level again: phases measured apart
	SituationHour     = "hora"       // a single level for one hour
)

// Situations lists the valid situations of the chegadas profile.
var Situations = []string{SituationNormal, SituationOpening, SituationOverload, SituationHour}

// SituationNames are the situation names shown to the user.
var SituationNames = map[string]string{
	SituationNormal: "normal", SituationOpening: "abertura", SituationOverload: "sobrecarga", SituationHour: "uma hora seguida",
}

// ArrivalsScenario names the rounds of the chegadas profile (files chegadas-<n>pm*).
const ArrivalsScenario = "chegadas"

// Phases of the sobrecarga situation, tagged on every request (k6 tag "fase").
var OverloadPhases = []string{"antes", "sobrecarga", "recuperacao"}

// Chegadas profile: k6 keeps VUs ready for the people in progress. With a peak rate
// of r people/min per flow, r × journey/60 VUs are busy at once. VUs are pre-allocated
// for typical journeys; up to the maximum journey (capped per flow) more VUs are
// created; beyond that, k6 drops the arrivals: "pessoas sem atendimento".
const (
	arrivalTypicalJourneySec = 30
	arrivalMaxJourneySec     = 300
	arrivalMaxVUsPerFlow     = 1000
	maxArrivalRate           = 20000 // people per minute in a level
	maxConcurrentUsers       = 2000
)

// MixedScenario names the rounds of the misto profile (files misto-<n>vus*).
const MixedScenario = "misto"

// Spike profile: share of the level kept before and after the surge, and how long the surge takes.
const (
	spikeBasePct = 20
	spikeJumpSec = 10
)

type Params struct {
	Scenarios []string `json:"cenarios"`
	Levels    []int    `json:"niveis"` // concurrent users for each round
	Duration  string   `json:"duracao"`
	// Gradual ramp-up (s): users enter gradually and then the load stays
	// constant for Duration. 0: all enter together (old runs).
	Ramp           int    `json:"rampa_s"`
	Seeder         string `json:"seeder"` // empty: migrations only
	RestoreDB      bool   `json:"restaurar_banco"`
	Warmup         string `json:"aquecimento"`
	WarmupScenario string `json:"cenario_aquecimento,omitempty"`
	PHP            string `json:"php"`
	AppCPU         string `json:"cpu_app"`
	AppMem         string `json:"mem_app"`
	DBCPU          string `json:"cpu_banco"`
	DBMem          string `json:"mem_banco"`
	// PHP processes: pm.max_children in default environment; Apache MaxRequestWorkers
	// (mpm_prefork) in the project image. 0: automatic (default) or image's own (Apache).
	FPMProcesses int           `json:"fpm_processos"`
	Worker       bool          `json:"worker"`
	Workers      []WorkerQueue `json:"workers"`
	Scheduler    bool          `json:"agendador"`
	// PostgreSQL with jit=off: JIT compiles "expensive" queries on every execution and,
	// in web applications, usually costs more than it saves.
	NoJIT bool `json:"sem_jit"`
	Redis bool `json:"redis"`
	// Only read from old runs; today it is Environment == EnvDockerfile.
	UseDockerfile bool              `json:"usar_dockerfile,omitempty"`
	AppPort       int               `json:"porta_app"`
	HTTPS         bool              `json:"https"`
	Targets       Targets           `json:"metas"`
	Variables     map[string]string `json:"variaveis"`

	// Environment parts (parts.go): each swappable without touching the others.
	Environment string   `json:"ambiente"`      // padrao, dockerfile or compose
	DB          string   `json:"banco"`         // mysql, mariadb or pgsql
	DBImage     string   `json:"banco_imagem"`  // e.g.: mysql:8.4, postgres:16-alpine, postgis/postgis:17-3.5
	DBSettings  []string `json:"banco_ajustes"` // server parameters (key=value)
	RedisImage  string   `json:"redis_imagem"`
	RedisCPU    string   `json:"cpu_redis"`
	RedisMem    string   `json:"mem_redis"`
	WebCPU      string   `json:"cpu_web"`
	WebMem      string   `json:"mem_web"`
	PHPIni      []string `json:"php_ini"` // extra php.ini directives (key=value)
	// PHP image base in the default environment: debian (glibc) or alpine (musl).
	Base string `json:"base"`
	// Compose environment: service receiving requests (on AppPort) and where artisan runs.
	ComposeEntry   string `json:"compose_entrada,omitempty"`
	ComposeArtisan string `json:"compose_artisan,omitempty"`
	// Apache without KeepAlive: like behind a reverse proxy, each request on its own connection.
	NoKeepAlive bool `json:"sem_keepalive,omitempty"`
	// Load profile (Profile* constants). Empty: escada (runs before profiles existed).
	Profile string `json:"perfil,omitempty"`
	// misto and chegadas profiles: weight of each scenario in the split (missing: 1).
	Weights map[string]int `json:"pesos,omitempty"`
	// chegadas profile: Situation* constants (empty: normal).
	Situation string `json:"situacao,omitempty"`
	// Variant of lab-carga/montagem.json applied over the parts, and the project's own
	// description of it: an assumption of the project (e.g. "how homologation runs"),
	// not something the lab checked.
	Variant     string `json:"variante,omitempty"`
	VariantNote string `json:"variante_descricao,omitempty"`
}

// Arrivals reports whether levels are people per minute (chegadas profile).
func (p Params) Arrivals() bool { return p.LoadProfile() == ProfileArrivals }

// SlowSeconds is when a request counts as stuck: the PHP-FPM slowlog, the provider's
// watchdog and the stuck-process sampler record it from then on. It follows the
// "maximum time" target (no request should take longer), within 3 to 30 s.
func (p Params) SlowSeconds() int {
	if p.Targets.MaxMs <= 0 {
		return 10
	}
	return min(max(int(p.Targets.MaxMs/1000+0.5), 3), 30)
}

// RoundBase is the file prefix of a round's results: <scenario>-<n>vus, or
// chegadas-<n>pm when the level is people per minute.
func (p Params) RoundBase(scenario string, level int) string {
	if p.Arrivals() {
		return fmt.Sprintf("%s-%dpm", scenario, level)
	}
	return fmt.Sprintf("%s-%dvus", scenario, level)
}

// LevelLabel describes a level for the user: "10 usuários" or "300 pessoas/min".
func (p Params) LevelLabel(level int) string {
	if p.Arrivals() {
		return fmt.Sprintf("%d pessoas/min", level)
	}
	return plural(level, "usuário", "usuários")
}

// LoadProfile is the load profile, with older runs as escada.
func (p Params) LoadProfile() string {
	if p.Profile == "" {
		return ProfileStairs
	}
	return p.Profile
}

// RoundScenarios names the rounds of each level: every scenario on its own or,
// in the misto profile, the single mix of all of them.
func (p Params) RoundScenarios() []string {
	switch p.LoadProfile() {
	case ProfileMixed:
		return []string{MixedScenario}
	case ProfileArrivals:
		return []string{ArrivalsScenario}
	}
	return p.Scenarios
}

// SplitByWeight splits a level (users or people per minute) among the scenarios in
// proportion to their weights (largest remainder), at least 1 each; the sum is the
// level whenever it is >= len(Scenarios).
func (p Params) SplitByWeight(vus int) []int {
	n := len(p.Scenarios)
	weights, total := make([]int, n), 0
	for i, c := range p.Scenarios {
		weights[i] = max(1, p.Weights[c])
		total += weights[i]
	}
	shares, split, sum := make([]float64, n), make([]int, n), 0
	for i, w := range weights {
		shares[i] = float64(vus) * float64(w) / float64(total)
		split[i] = max(1, int(shares[i]))
		sum += split[i]
	}
	// Hands out (or takes back) one user at a time from the scenario furthest from its share.
	for sum != vus {
		best, bestGap := -1, 0.0
		for i := range split {
			gap := shares[i] - float64(split[i]) // users still missing to reach its share
			if sum > vus {
				if split[i] <= 1 {
					continue
				}
				gap = -gap // users above its share
			}
			if best < 0 || gap > bestGap {
				best, bestGap = i, gap
			}
		}
		if best < 0 {
			break // fewer users than scenarios: each one keeps its single user
		}
		if sum < vus {
			split[best]++
			sum++
		} else {
			split[best]--
			sum--
		}
	}
	return split
}

func DefaultParams(u *Upload) Params {
	d := u.Detection
	p := Params{
		Scenarios: d.Scenarios, Levels: []int{1, 5, 10, 20}, Duration: "1m", Ramp: 10,
		RestoreDB: true, PHP: d.SuggestedPHP,
		AppCPU: "2", AppMem: "1g", DBCPU: "2", DBMem: "1g",
		Worker: true, Workers: d.Workers, Scheduler: d.Scheduler,
		Redis: d.Redis, AppPort: d.DockerPort,
		Targets: defaultTargets, Variables: map[string]string{},
		Environment: EnvDefault, DB: u.DB, Base: "debian", Profile: ProfileStairs,
	}
	if len(p.Workers) == 0 {
		p.Workers = []WorkerQueue{{Queues: "default", CPU: "0.5", Mem: "512m"}}
	}
	if len(d.Seeders) > 0 {
		p.Seeder = d.Seeders[0]
	}
	if c := d.Compose; c != nil && c.Error == "" && c.Entry != "" {
		// Follows the project: its compose if understood, otherwise its Dockerfile,
		// otherwise the lab's default Laravel environment.
		// Project compose exists and was understood: becomes the suggestion, just like the dev runs it.
		p.Environment, p.ComposeEntry, p.ComposeArtisan, p.AppPort = EnvCompose, c.Entry, c.Artisan, c.EntryPort
		if c.DBImage != "" && engineFromImage(c.DBImage) == p.DB {
			p.DBImage = c.DBImage
		}
		if c.RedisImage != "" {
			p.Redis, p.RedisImage = true, c.RedisImage
		}
	} else if d.Dockerfile {
		// No understood compose: the project's own image, as its pipeline builds it.
		p.Environment = EnvDockerfile
	}
	if p.AppPort == 0 {
		p.AppPort = 80
	}
	p.HTTPS = p.AppPort == 443 || p.AppPort == 8443
	p.Normalize(u.DB)
	// Finally: what the dev pinned in the repository (lab-carga/montagem.json) overrides detection.
	if len(d.Setup) > 0 {
		applySetup(&p, d.Setup)
		p.Normalize(u.DB)
	}
	return p
}

// WorkerQueue is a worker (php artisan queue:work) with the queues it consumes and its limits.
type WorkerQueue struct {
	Queues string `json:"filas"` // "pdfs" or "emails-acesso,emails-notificacoes"
	CPU    string `json:"cpu"`
	Mem    string `json:"mem"`
}

// Service is the container name in compose: worker-<first queue>.
func (w WorkerQueue) Service(i int) string {
	name := regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(strings.ToLower(strings.Split(w.Queues, ",")[0]), "-")
	return fmt.Sprintf("worker-%d-%s", i+1, strings.Trim(name, "-"))
}

// Step feeds the run progress bar.
type Step struct {
	Name       string     `json:"nome"`
	Status     StepStatus `json:"status"`
	StartedAt  *time.Time `json:"inicio,omitempty"`
	FinishedAt *time.Time `json:"fim,omitempty"`
	Estimate   int        `json:"estimativa_s,omitempty"`
	// Result of the completed step, shown below it during execution.
	Summary string        `json:"resumo,omitempty"`
	Round   *RoundSummary `json:"rodada,omitempty"`
}

// RoundSummary is the essential summary of a load round, compared against targets.
type RoundSummary struct {
	Requests     int               `json:"requisicoes"`
	ReqPerSec    float64           `json:"req_s"`
	P50          float64           `json:"p50"`
	P95          float64           `json:"p95"`
	ConnectP95   float64           `json:"p95_conexao"`
	Max          float64           `json:"max"`
	ErrorsPct    float64           `json:"erros_pct"`
	ChecksPct    float64           `json:"checks_pct"`
	HasChecks    bool              `json:"tem_checks"`
	Status       string            `json:"status"`
	StatusP95    string            `json:"status_p95"`
	StatusErrors string            `json:"status_erros"`
	StatusChecks string            `json:"status_checks"`
	Resources    []Resource        `json:"recursos"`
	Slowest      []*EndpointReport `json:"lentos,omitempty"` // endpoints with highest p95
	OOM          bool              `json:"oom,omitempty"`
	Dropped      int               `json:"sem_atendimento,omitempty"`
	Phases       []PhaseReport     `json:"fases,omitempty"`
	Recovered    *bool             `json:"recuperou,omitempty"`
}

func summarizeLevel(n *LevelReport) *RoundSummary {
	r := &RoundSummary{Requests: n.Requests, ReqPerSec: n.ReqPerSec, P50: n.P50, P95: n.P95, ConnectP95: n.ConnectP95, Max: n.Max,
		ErrorsPct: n.ErrorsPct, ChecksPct: n.ChecksPct, HasChecks: n.HasChecks, Status: n.Status,
		StatusP95: n.StatusP95, StatusErrors: n.StatusErrors, StatusChecks: n.StatusChecks, OOM: n.OOM,
		Dropped: n.Dropped, Phases: n.Phases, Recovered: n.Recovered}
	for _, rc := range n.Resources {
		if rc.Service == "app" || rc.Service == "web" || rc.Service == "db" || rc.Service == "redis" {
			r.Resources = append(r.Resources, rc)
		}
	}
	slowest := append([]*EndpointReport{}, n.Endpoints...)
	sort.Slice(slowest, func(i, j int) bool { return slowest[i].P95 > slowest[j].P95 })
	r.Slowest = slowest[:min(3, len(slowest))]
	return r
}

func (s Step) Duration() time.Duration {
	if s.StartedAt == nil {
		return 0
	}
	end := time.Now()
	if s.FinishedAt != nil {
		end = *s.FinishedAt
	}
	return end.Sub(*s.StartedAt).Round(time.Second)
}

type Run struct {
	ID          string            `json:"id"`
	Upload      string            `json:"envio"`
	Project     string            `json:"projeto"`
	Condition   string            `json:"condicao"`
	Requester   string            `json:"solicitante"`
	UserID      int64             `json:"usuario_id,omitempty"`
	DB          string            `json:"banco"`
	Params      Params            `json:"parametros"`
	Status      string            `json:"status"`
	Error       string            `json:"erro,omitempty"`
	Steps       []Step            `json:"etapas"`
	Environment map[string]string `json:"ambiente,omitempty"`
	// CPU (% of a core) and memory (bytes) limits of each measured service, by
	// label used in metrics (app, web, db, redis, worker-...). Empty in old runs.
	Limits     map[string][2]float64 `json:"limites,omitempty"`
	Branch     string                `json:"branch,omitempty"`
	Commit     string                `json:"commit,omitempty"` // upload coming from repository
	Verdict    *Verdict              `json:"veredito,omitempty"`
	CreatedAt  time.Time             `json:"criada_em"`
	StartedAt  *time.Time            `json:"iniciada_em,omitempty"`
	FinishedAt *time.Time            `json:"terminada_em,omitempty"`
	// Repeat: this run belongs to a series that repeats the test until a condition shows up.
	Repeat *RepeatSeries `json:"repeticao,omitempty"`
}

func (e *Run) Active() bool { return e.Status == StatusQueued || e.Status == StatusRunning }

// Legal moves: queued -> running or failed/canceled/stopped; running -> any
// terminal status. Terminal states cannot be reopened.
func (e *Run) transition(to string) error {
	allowed := false
	switch e.Status {
	case StatusQueued:
		allowed = to == StatusRunning || to == StatusFailed || to == StatusCanceled || to == StatusStopped
	case StatusRunning:
		allowed = to == StatusDone || to == StatusFailed || to == StatusCanceled || to == StatusStopped
	}
	if !allowed {
		return fmt.Errorf("transição de execução inválida: %s → %s", e.Status, to)
	}
	e.Status = to
	return nil
}

func (e *Run) start(at time.Time) error {
	if err := e.transition(StatusRunning); err != nil {
		return err
	}
	e.StartedAt = &at
	return nil
}

// Finish ends the run. Every terminal status goes through here, so the end time is
// always recorded and no step is left running on the progress bar.
func (e *Run) Finish(status, reason string, at time.Time) error {
	if status == StatusRunning {
		return fmt.Errorf("%s não encerra uma execução", status)
	}
	if err := e.transition(status); err != nil {
		return err
	}
	e.Error, e.FinishedAt = reason, &at
	for i := range e.Steps {
		if e.Steps[i].Status == StepRunning {
			stepStatus := StepFailed
			if status == StatusDone {
				stepStatus = StepOK
			}
			e.Steps[i].Status, e.Steps[i].FinishedAt = stepStatus, &at
		}
	}
	return nil
}

func (e *Run) Duration() time.Duration {
	if e.StartedAt == nil {
		return 0
	}
	end := time.Now()
	if e.FinishedAt != nil {
		end = *e.FinishedAt
	}
	return end.Sub(*e.StartedAt).Round(time.Second)
}

func (e *Run) CurrentStep() *Step {
	for i := range e.Steps {
		if e.Steps[i].Status == StepRunning {
			return &e.Steps[i]
		}
	}
	return nil
}

// ProgressBar holds the progress bar numbers: the browser advances the running
// step by the clock, without waiting for another server update.
type ProgressBar struct {
	Done      float64 `json:"feito"`  // estimated seconds of completed steps
	Total     float64 `json:"total"`  // total estimated seconds
	StartedAt int64   `json:"inicio"` // start of the running step (Unix ms), 0 if none
	Est       float64 `json:"est"`    // estimated seconds of the running step
}

func (e *Run) ProgressBar() ProgressBar {
	var b ProgressBar
	for _, st := range e.Steps {
		est := float64(max(st.Estimate, 5))
		b.Total += est
		switch st.Status {
		case StepOK, StepFailed:
			b.Done += est
		case StepRunning:
			if st.StartedAt != nil {
				b.StartedAt, b.Est = st.StartedAt.UnixMilli(), est
			}
		}
	}
	return b
}

// Progress estimates the percentage completed from the expected time of each step.
func (e *Run) Progress() int {
	b := e.ProgressBar()
	if b.Total == 0 {
		return 0
	}
	done := b.Done
	if b.StartedAt != 0 {
		done += min(time.Since(time.UnixMilli(b.StartedAt)).Seconds(), b.Est*0.95)
	}
	return int(done / b.Total * 100)
}

func parseSeconds(duration string) int {
	d, err := time.ParseDuration(duration)
	if err != nil {
		return 60
	}
	return int(d.Seconds())
}

// expectedSteps builds the progress bar list with the estimated time for each step.
func expectedSteps(p Params) []Step {
	steps := make([]Step, stepFirstRound)
	steps[stepBuild] = Step{Name: "Construir a imagem", Estimate: 240}
	steps[stepEnvironment] = Step{Name: "Subir o ambiente", Estimate: 30}
	steps[stepDatabase] = Step{Name: "Preparar o banco", Estimate: 60}
	for _, c := range p.RoundScenarios() {
		for _, n := range p.Levels {
			steps = append(steps, Step{Name: fmt.Sprintf("%s · %s", c, p.LevelLabel(n)), Estimate: parseSeconds(p.Duration) + p.Ramp + 20})
		}
	}
	steps = append(steps, Step{Name: "Gerar o relatório", Estimate: 10})
	for i := range steps {
		steps[i].Status = StepPending
	}
	return steps
}

var (
	validDuration = regexp.MustCompile(`^[1-9][0-9]{0,2}[sm]$`)
	validVariable = regexp.MustCompile(`^[A-Z_][A-Z0-9_]{0,63}$`)
	cpuResource   = regexp.MustCompile(`^(0\.[0-9]{1,2}|[1-9](\.[05])?|1[0-6])$`)
	validQueues   = regexp.MustCompile(`^[A-Za-z0-9_.:-]+(,[A-Za-z0-9_.:-]+)*$`)
	memResource   = regexp.MustCompile(`^[1-9][0-9]{0,4}[mg]$`)
	className     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_\\]{0,120}$`)
)

// Variables defined by the lab for the environment to work.
var reservedVars = map[string]bool{
	"BASE_URL": true, "PATH": true, "HOME": true, "APP_KEY": true,
	"DB_CONNECTION": true, "DB_HOST": true, "DB_PORT": true, "DB_DATABASE": true, "DB_USERNAME": true, "DB_PASSWORD": true,
}

func validate(u *Upload, p *Params) error {
	if len(p.Scenarios) == 0 {
		return fmt.Errorf("escolha ao menos um cenário")
	}
	// A repeated flow would run twice in misto (two setups, double load without
	// showing it in the weights); proportions come from pesos.
	unique := make([]string, 0, len(p.Scenarios))
	for _, c := range p.Scenarios {
		if !contains(u.Detection.Scenarios, c) {
			return fmt.Errorf("cenário desconhecido: %q", c)
		}
		if !contains(unique, c) {
			unique = append(unique, c)
		}
	}
	p.Scenarios = unique
	if p.Warmup == "" {
		p.Warmup = "frio"
	}
	if p.Warmup != "frio" && p.Warmup != "quente" {
		return fmt.Errorf("aquecimento deve ser frio ou quente")
	}
	if p.WarmupScenario != "" && !contains(u.Detection.Scenarios, p.WarmupScenario) {
		return fmt.Errorf("cenário de aquecimento desconhecido")
	}
	if len(p.Levels) == 0 || len(p.Levels) > 8 {
		return fmt.Errorf("informe de 1 a 8 níveis de carga")
	}
	sort.Ints(p.Levels)
	for i, v := range p.Levels {
		if p.Arrivals() && (v < 1 || v > maxArrivalRate) {
			return fmt.Errorf("pessoas por minuto fora do intervalo 1–%d: %d", maxArrivalRate, v)
		}
		if !p.Arrivals() && (v < 1 || v > maxConcurrentUsers) {
			return fmt.Errorf("usuários simultâneos fora do intervalo 1–%d: %d", maxConcurrentUsers, v)
		}
		if i > 0 && v == p.Levels[i-1] {
			return fmt.Errorf("nível repetido: %d", v)
		}
	}
	if !validDuration.MatchString(p.Duration) || parseSeconds(p.Duration) < 30 || parseSeconds(p.Duration) > 3600 {
		return fmt.Errorf("duração de cada nível deve ficar entre 30s e 60m")
	}
	if err := validateProfile(p); err != nil {
		return err
	}
	if p.Ramp < 0 || p.Ramp > 300 {
		return fmt.Errorf("entrada gradual deve ficar entre 0 e 300 s")
	}
	if p.Seeder != "" && !className.MatchString(p.Seeder) {
		return fmt.Errorf("seeder inválido")
	}
	if !contains(PHPVersions, p.PHP) {
		return fmt.Errorf("versão do PHP inválida")
	}
	p.Normalize(u.DB)
	if err := validateParts(u, p); err != nil {
		return err
	}
	for _, c := range []string{p.AppCPU, p.DBCPU, p.RedisCPU, p.WebCPU} {
		if !cpuResource.MatchString(c) {
			return fmt.Errorf("CPU inválida: %q", c)
		}
	}
	for _, m := range []string{p.AppMem, p.DBMem, p.RedisMem, p.WebMem} {
		if !memResource.MatchString(m) {
			return fmt.Errorf("memória inválida: %q (ex.: 512m, 1g)", m)
		}
	}
	// In the project compose, workers are its own services (queue:work), not this list.
	if p.Worker && p.Environment != EnvCompose {
		if len(p.Workers) == 0 || len(p.Workers) > 8 {
			return fmt.Errorf("informe de 1 a 8 workers da fila")
		}
		for _, w := range p.Workers {
			if !validQueues.MatchString(w.Queues) || !cpuResource.MatchString(w.CPU) || parseCPU(w.CPU) <= 0 || !memResource.MatchString(w.Mem) {
				return fmt.Errorf("worker inválido: %q %q %q (use: filas CPU memória, ex.: pdfs 0.5 512m)", w.Queues, w.CPU, w.Mem)
			}
		}
	}
	if p.FPMProcesses < 0 || p.FPMProcesses > 256 {
		return fmt.Errorf("processos PHP-FPM fora do intervalo 0–256")
	}
	if p.AppPort < 1 || p.AppPort > 65535 {
		return fmt.Errorf("porta inválida")
	}
	if err := validateTargets(&p.Targets); err != nil {
		return err
	}
	for k, v := range p.Variables {
		if !validVariable.MatchString(k) || reservedVars[k] || strings.HasPrefix(k, "K6_") || strings.HasPrefix(k, "LAB_INTERNO") {
			return fmt.Errorf("variável inválida ou reservada: %q", k)
		}
		if len(v) > 1000 || strings.ContainsAny(v, "\n\r\x00") {
			return fmt.Errorf("valor inválido para %s", k)
		}
	}
	return nil
}

// validateProfile checks the load profile and keeps weights and situation only where they apply.
func validateProfile(p *Params) error {
	if p.Profile == "" {
		p.Profile = ProfileStairs
	}
	if !contains(Profiles, p.Profile) {
		return fmt.Errorf("perfil de carga inválido: %q (use escada, misto, pico, resistencia ou chegadas)", p.Profile)
	}
	if p.Profile == ProfileSoak && len(p.Levels) != 1 {
		return fmt.Errorf("o perfil resistência usa um único nível de usuários")
	}
	if p.Profile != ProfileArrivals {
		p.Situation = ""
	} else {
		if p.Situation == "" {
			p.Situation = SituationNormal
		}
		if !contains(Situations, p.Situation) {
			return fmt.Errorf("situação inválida: %q (use normal, abertura, sobrecarga ou hora)", p.Situation)
		}
		if p.Situation == SituationHour {
			if len(p.Levels) != 1 {
				return fmt.Errorf("a situação uma hora seguida usa um único nível de pessoas por minuto")
			}
			p.Duration = "60m" // the situation is the hour itself
		}
		if p.Situation == SituationOverload && parseSeconds(p.Duration) < 60 {
			return fmt.Errorf("a sobrecarga precisa de rodadas de ao menos 1 minuto (três fases de um terço)")
		}
	}
	if p.Profile != ProfileMixed && p.Profile != ProfileArrivals {
		p.Weights = nil
		return nil
	}
	if p.Levels[0] < len(p.Scenarios) {
		if p.Profile == ProfileArrivals {
			return fmt.Errorf("cada nível precisa de ao menos %d pessoas por minuto (uma por cenário)", len(p.Scenarios))
		}
		return fmt.Errorf("no perfil misto cada nível precisa de ao menos %d usuários (um por cenário)", len(p.Scenarios))
	}
	weights := map[string]int{}
	for c, w := range p.Weights {
		if !contains(p.Scenarios, c) {
			continue // weight of a scenario left out of this test
		}
		if w < 1 || w > 100 {
			return fmt.Errorf("peso do cenário %s deve ficar entre 1 e 100", c)
		}
		weights[c] = w
	}
	p.Weights = weights
	if len(weights) == 0 {
		p.Weights = nil
	}
	return nil
}

// validateTargets checks the targets; groups need a name, a prefix and their own p95.
func validateTargets(t *Targets) error {
	if t.P95Ms <= 0 || t.ErrorsPct < 0 || t.ChecksPct < 0 || t.ChecksPct > 100 || t.MaxMs < 0 {
		return fmt.Errorf("metas inválidas")
	}
	if len(t.Groups) > 30 {
		return fmt.Errorf("informe no máximo 30 grupos de metas")
	}
	for i := range t.Groups {
		g := &t.Groups[i]
		g.Name, g.Prefix = strings.TrimSpace(g.Name), strings.TrimSpace(g.Prefix)
		if g.Name == "" || len(g.Name) > 80 || g.Prefix == "" || len(g.Prefix) > 200 || g.P95Ms <= 0 {
			return fmt.Errorf("grupo de metas inválido: %q (informe nome, início do nome das requisições e p95 em ms)", g.Name)
		}
	}
	if len(t.Groups) == 0 {
		t.Groups = nil
	}
	t.ProductionPeak = strings.TrimSpace(t.ProductionPeak)
	if utf8.RuneCountInString(t.ProductionPeak) > 200 {
		return fmt.Errorf("pico real em produção: use no máximo 200 caracteres")
	}
	return nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func (l *Lab) RunDir(id string) string { return filepath.Join(l.dataDir, "execucoes", id) }

var validID = regexp.MustCompile(`^[0-9]{8}-[0-9]{6}-[a-z0-9-]+$`)

func (l *Lab) NewRun(u *Upload, p Params, requester string, userIDs ...int64) (*Run, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.frozenFor != "" {
		return nil, errors.New(l.frozenFor + " em andamento: aguarde para criar novos testes")
	}
	if err := ApplyVariant(u, &p); err != nil {
		return nil, err
	}
	if err := validate(u, &p); err != nil {
		return nil, err
	}
	now := time.Now()
	var userID int64
	if len(userIDs) > 0 {
		userID = userIDs[0]
	}
	e := &Run{Upload: u.ID, Project: u.Project, Requester: requester, UserID: userID, DB: p.DB, Branch: u.Branch, Commit: u.Commit,
		Params: p, Status: StatusQueued, CreatedAt: now, Steps: expectedSteps(p)}
	if l.Demo {
		for i := range e.Steps {
			e.Steps[i].Estimate = 1
		}
	}
	e.Condition = l.conditionSignature(p, e.DB)
	suffix := u.ID
	if len(suffix) > 16 {
		suffix = strings.TrimPrefix(suffix[16:], "-")
	}
	base := now.Format("20060102-150405") + "-" + slugify(suffix)
	e.ID = base
	for i := 2; ; i++ {
		if err := os.Mkdir(l.RunDir(e.ID), 0o755); err == nil {
			break
		} else if !os.IsExist(err) {
			return nil, err
		}
		e.ID = fmt.Sprintf("%s-%d", base, i)
	}
	return e, l.Save(e)
}

func (l *Lab) Save(e *Run) error {
	b, err := json.MarshalIndent(e, "", "  ")
	if err != nil {
		return err
	}
	if err := l.DB.SaveRun(b); err != nil {
		return err
	}
	l.events.publish(Event{ID: e.ID, State: b})
	return nil
}

func (l *Lab) LoadRun(id string) (*Run, error) {
	if !validID.MatchString(id) && !(l.Demo && (id == "demo-baseline" || id == "demo-current")) {
		return nil, os.ErrNotExist
	}
	b, err := l.DB.LoadRun(id)
	if err != nil {
		return nil, err
	}
	var e Run
	if err := json.Unmarshal(b, &e); err != nil {
		return nil, err
	}
	e.Params.Normalize(e.DB)
	return &e, nil
}

// ListRuns returns runs from newest to oldest.
func (l *Lab) ListRuns() []*Run {
	data, _ := l.DB.ListRuns("")
	var list []*Run
	for _, b := range data {
		var e Run
		if json.Unmarshal(b, &e) == nil {
			e.Params.Normalize(e.DB)
			list = append(list, &e)
		}
	}
	return list
}
