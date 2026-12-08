// Package system periodically collects live host metrics for the lab monitor
// (web via SSE and TUI): CPU per lab group, memory, disk, network, test
// containers, and numbers from the k6 REST API. It does not import other
// project packages.
package system

import (
	"context"
	"os"
	"sync"
	"time"
)

// Config defines what to measure. An empty field disables the corresponding collector.
type Config struct {
	DataDir         string        // data directory; the disk containing it is measured
	SystemCPUs      string        // cpuset for system cores, e.g. "0-1"
	TargetCPUs      string        // cpuset for target environment cores, e.g. "2-9"
	GeneratorCPUs   string        // cpuset for k6 generator cores, e.g. "10-11"
	ComposeProject  string        // compose project for lab services, e.g. "lab"
	ContainerPrefix string        // standalone container name prefix to track, e.g. "lab-k6-"
	K6Addr          string        // k6 REST API address, e.g. "127.0.0.1:18665"
	Interval        time.Duration // default 1s
	History         int           // stored samples, default 300
}

// Sample is a complete reading. Network, disk, and CPU rates are computed from
// the delta with the previous sample; the first sample has zero rates (CPU: average since boot).
type Sample struct {
	At         time.Time   `json:"em"`
	CPU        CPU         `json:"cpu"`
	Memory     Memory      `json:"memoria"`
	Disk       Disk        `json:"disco"`
	Network    Network     `json:"rede"`
	Load       [3]float64  `json:"carga"`
	UptimeSec  int64       `json:"uptime_s"`
	Containers []Container `json:"containers"`
	K6         K6          `json:"k6"`
	Warnings   []string    `json:"avisos,omitempty"` // collectors that failed in this sample
}

// CPU holds total utilization, per-logical-core usage, and the average of each lab group.
type CPU struct {
	Total     float64 `json:"total"`
	Cores     []Core  `json:"nucleos"`
	System    Group   `json:"sistema"`
	Target    Group   `json:"alvo"`
	Generator Group   `json:"gerador"`
}

// Core is a logical CPU (the same index used in Docker cpuset).
type Core struct {
	ID      int     `json:"id"`
	Percent float64 `json:"percentual"`
}

// Group is a reserved range of cores. Average is the mean across cores present
// in the reading; a group with no cores has average 0.
type Group struct {
	Cores   []int   `json:"nucleos"`
	Average float64 `json:"media"`
}

// Memory follows `free`: Used excludes page cache, Available includes reclaimable cache.
type Memory struct {
	Total     uint64  `json:"total"`
	Used      uint64  `json:"usada"`
	Available uint64  `json:"disponivel"`
	Percent   float64 `json:"percentual"`
	Swap      Swap    `json:"swap"`
}

type Swap struct {
	Total   uint64  `json:"total"`
	Used    uint64  `json:"usada"`
	Percent float64 `json:"percentual"`
}

// Disk is the partition containing DataDir. Device is empty when the partition
// cannot be mapped to a block device with I/O counters (e.g. overlay).
type Disk struct {
	Path     string  `json:"caminho"`
	Device   string  `json:"dispositivo"`
	Total    uint64  `json:"total"`
	Used     uint64  `json:"usado"`
	Free     uint64  `json:"livre"`
	Percent  float64 `json:"percentual"`
	ReadBps  float64 `json:"leitura_bps"`
	WriteBps float64 `json:"escrita_bps"`
}

// Network sums all interfaces except loopback.
type Network struct {
	RxBps   float64 `json:"recebido_bps"`
	TxBps   float64 `json:"enviado_bps"`
	TotalRx uint64  `json:"total_recebido"`
	TotalTx uint64  `json:"total_enviado"`
}

// Container is a lab or test container. Docker stats (CPU %, memory) arrive via
// stream; limits come from inspect.
type Container struct {
	ID            string  `json:"id"` // first 12 characters
	Name          string  `json:"nome"`
	Service       string  `json:"servico"` // com.docker.compose.service label; empty for standalone containers
	Origin        string  `json:"origem"`  // "compose" or "prefixo"
	CPUPercent    float64 `json:"cpu_percentual"`
	MemoryUsed    uint64  `json:"memoria_usada"`
	MemoryLimit   uint64  `json:"memoria_limite"` // if unlimited in container: host memory, matching docker stats
	MemoryPercent float64 `json:"memoria_percentual"`
	CPULimit      float64 `json:"limite_cpu"` // in CPUs; 0 = unlimited
}

// K6 holds metrics from the k6 REST API. Active=false when the API does not
// respond (k6 absent or finished), which is normal outside a test run.
type K6 struct {
	Active           bool    `json:"ativo"`
	Running          bool    `json:"rodando"`
	VUs              int     `json:"vus"`
	MaxVUs           int     `json:"vus_maximo"`
	ReqPerSec        float64 `json:"req_por_segundo"` // derived from http_reqs between samples
	Requests         uint64  `json:"requisicoes"`
	DurationMs       float64 `json:"duracao_ms"`
	DurationMetric   string  `json:"duracao_medida"` // "p(95)", "p(90)" or "avg"
	FailurePercent   float64 `json:"falha_percentual"`
	Iterations       uint64  `json:"iteracoes"`
	IterationsPerSec float64 `json:"iteracoes_por_segundo"`
}

// Info holds static host metadata, read once in New.
// Unavailable fields remain empty or zero.
type Info struct {
	Hostname    string `json:"hostname"`
	OS          string `json:"so"`
	Kernel      string `json:"kernel"`
	CPUModel    string `json:"modelo_cpu"`
	Cores       int    `json:"nucleos"`
	TotalMemory uint64 `json:"memoria_total"`
}

// Monitor samples the host in Start and publishes readings to readers and subscribers.
type Monitor struct {
	cfg       Config
	info      Info
	groups    cpuGroups
	diskDev   string // block device for DataDir, empty if unknown
	docker    *dockerMonitor
	k6        *k6Client
	warnings0 []string // configuration errors, repeated in every sample

	// Only mutated by the Start goroutine.
	prev prevState

	mu          sync.RWMutex
	latest      Sample
	hasLatest   bool
	history     []Sample
	subscribers map[int]chan Sample
	nextID      int
}

// New prepares the monitor without starting collection. Configuration errors
// (invalid cpuset, unsupported DOCKER_HOST) do not stop the monitor: they appear in Sample.Warnings.
func New(cfg Config) *Monitor {
	if cfg.Interval <= 0 {
		cfg.Interval = time.Second
	}
	if cfg.History <= 0 {
		cfg.History = 300
	}
	m := &Monitor{cfg: cfg, subscribers: map[int]chan Sample{}}
	m.info = readInfo()

	var errs []string
	var err error
	if m.groups.system, err = parseCPUset(cfg.SystemCPUs); err != nil {
		errs = append(errs, "cpus do sistema: "+err.Error())
	}
	if m.groups.target, err = parseCPUset(cfg.TargetCPUs); err != nil {
		errs = append(errs, "cpus do alvo: "+err.Error())
	}
	if m.groups.generator, err = parseCPUset(cfg.GeneratorCPUs); err != nil {
		errs = append(errs, "cpus do gerador: "+err.Error())
	}
	m.warnings0 = errs

	if cfg.DataDir != "" {
		m.diskDev = deviceFor(cfg.DataDir)
	}
	if cfg.ComposeProject != "" || cfg.ContainerPrefix != "" {
		m.docker = newDockerMonitor(os.Getenv("DOCKER_HOST"), cfg.ComposeProject, cfg.ContainerPrefix)
	}
	if cfg.K6Addr != "" {
		m.k6 = newK6Client(cfg.K6Addr)
	}
	return m
}

// Start samples every Interval until ctx is done; blocks. Run in a goroutine.
// Stops container followers on exit.
func (m *Monitor) Start(ctx context.Context) {
	if m.docker != nil {
		m.docker.start(ctx)
		defer m.docker.stop()
	}
	m.prev = prevState{}
	t := time.NewTicker(m.cfg.Interval)
	defer t.Stop()
	for {
		m.sample(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// sample performs a full reading and publishes it. Each collector handles its own
// error so one failure does not block the others.
func (m *Monitor) sample(ctx context.Context) {
	s := Sample{At: time.Now(), Containers: []Container{}}
	s.Warnings = append(s.Warnings, m.warnings0...)
	warn := func(part string, err error) {
		if err != nil {
			s.Warnings = append(s.Warnings, part+": "+err.Error())
		}
	}

	warn("cpu", m.collectCPU(&s))
	warn("memoria", m.collectMemory(&s))
	warn("disco", m.collectDisk(&s))
	warn("rede", m.collectNetwork(&s))
	warn("host", m.collectHost(&s))
	m.prev.ok = true
	m.prev.at = s.At

	if m.docker != nil {
		ctxD, cancel := context.WithTimeout(ctx, 2*time.Second)
		list, err := m.docker.sync(ctxD)
		cancel()
		warn("docker", err)
		if list != nil {
			s.Containers = list
		}
	}
	if m.k6 != nil {
		ctxK, cancel := context.WithTimeout(ctx, 2*time.Second)
		s.K6 = m.k6.collect(ctxK, s.At)
		cancel()
	}
	m.publish(s)
}

// Info returns static host metadata.
func (m *Monitor) Info() Info {
	return m.info
}

// Latest returns the most recent sample; the bool is false before the first sample.
func (m *Monitor) Latest() (Sample, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.latest, m.hasLatest
}

// History returns recent samples from oldest to newest.
// Internal slices (cores, containers) are shared: do not mutate them.
func (m *Monitor) History() []Sample {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Sample, len(m.history))
	copy(out, m.history)
	return out
}

// Subscribe receives every published sample. Delivery never blocks the sampler:
// slow readers drop samples. Call the returned function to unsubscribe.
func (m *Monitor) Subscribe() (<-chan Sample, func()) {
	ch := make(chan Sample, 2)
	m.mu.Lock()
	id := m.nextID
	m.nextID++
	m.subscribers[id] = ch
	m.mu.Unlock()

	var once sync.Once
	cancel := func() {
		once.Do(func() {
			m.mu.Lock()
			defer m.mu.Unlock()
			delete(m.subscribers, id)
			close(ch)
		})
	}
	return ch, cancel
}

// publish stores the sample in history and delivers it to subscribers without blocking.
// Sending and channel closing happen under the same lock, preventing sends on closed channels.
func (m *Monitor) publish(s Sample) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.latest = s
	m.hasLatest = true
	if len(m.history) == m.cfg.History {
		copy(m.history, m.history[1:])
		m.history = m.history[:len(m.history)-1]
	}
	m.history = append(m.history, s)
	for _, ch := range m.subscribers {
		select {
		case ch <- s:
		default:
		}
	}
}
