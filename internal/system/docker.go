package system

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
)

const defaultDockerSocket = "/var/run/docker.sock"

// Docker CLI uses 100 ms as the default CFS period when the container does not specify one.
const defaultCFSPeriod = 100000

// dockerClient talks directly to the Engine API over the Unix socket. It intentionally
// avoids the Docker SDK: we only need three endpoints and the SDK pulls in too many dependencies.
type dockerClient struct {
	http *http.Client // no Timeout: the stats stream stays open
	base string
}

// newDockerMonitor prepares container tracking. A non-unix:// DOCKER_HOST is
// unsupported; the error is stored and reported in sample warnings.
func newDockerMonitor(host, project, prefix string) *dockerMonitor {
	m := &dockerMonitor{project: project, prefix: prefix, following: map[string]*follower{}}
	socket := defaultDockerSocket
	if host != "" {
		path, ok := strings.CutPrefix(host, "unix://")
		if !ok {
			m.err = fmt.Errorf("DOCKER_HOST %q não suportado: use unix://", host)
			return m
		}
		socket = path
	}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socket)
		},
	}
	m.cli = &dockerClient{http: &http.Client{Transport: transport}, base: "http://docker"}
	return m
}

func (c *dockerClient) get(ctx context.Context, path string, target any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("docker %s: %s: %s", path, resp.Status, strings.TrimSpace(string(body)))
	}
	return json.NewDecoder(resp.Body).Decode(target)
}

// stats delivers each reading from the stream until ctx ends. Cancellation is not an error.
func (c *dockerClient) stats(ctx context.Context, id string, deliver func(dockerStats)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/containers/"+id+"/stats?stream=true", nil)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("docker stats %s: %s", id[:min(12, len(id))], resp.Status)
	}
	dec := json.NewDecoder(resp.Body)
	for {
		var st dockerStats
		if err := dec.Decode(&st); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		deliver(st)
	}
}

// dockerListItem is the subset of /containers/json we use.
type dockerListItem struct {
	Id     string
	Names  []string
	Labels map[string]string
}

// dockerHostConfig holds container limits in HostConfig.
type dockerHostConfig struct {
	Memory    int64
	NanoCpus  int64
	CpuQuota  int64
	CpuPeriod int64
}

// dockerInspect is the subset of /containers/{id}/json we use: container limits.
type dockerInspect struct {
	HostConfig dockerHostConfig
}

type dockerCPU struct {
	CPUUsage struct {
		TotalUsage  uint64   `json:"total_usage"`
		PercpuUsage []uint64 `json:"percpu_usage"`
	} `json:"cpu_usage"`
	SystemCPUUsage uint64 `json:"system_cpu_usage"`
	OnlineCPUs     uint32 `json:"online_cpus"`
}

type dockerMemory struct {
	Usage uint64            `json:"usage"`
	Limit uint64            `json:"limit"`
	Stats map[string]uint64 `json:"stats"`
}

// dockerStats is a single stream reading. precpu comes from the daemon itself, so
// each reading's CPU usage is computed from the delta without keeping state here.
type dockerStats struct {
	CPUStats    dockerCPU    `json:"cpu_stats"`
	PreCPUStats dockerCPU    `json:"precpu_stats"`
	MemoryStats dockerMemory `json:"memory_stats"`
}

// dockerCPUPercent follows the `docker stats` formula: the fraction of system
// time used by the container multiplied by the number of online CPUs.
// Returns false on the first reading when there is no baseline yet.
func dockerCPUPercent(st dockerStats) (float64, bool) {
	if st.PreCPUStats.SystemCPUUsage == 0 {
		return 0, false
	}
	cpuDelta := float64(st.CPUStats.CPUUsage.TotalUsage) - float64(st.PreCPUStats.CPUUsage.TotalUsage)
	sysDelta := float64(st.CPUStats.SystemCPUUsage) - float64(st.PreCPUStats.SystemCPUUsage)
	if sysDelta <= 0 || cpuDelta < 0 {
		return 0, false
	}
	online := float64(st.CPUStats.OnlineCPUs)
	if online == 0 {
		online = float64(len(st.CPUStats.CPUUsage.PercpuUsage))
	}
	if online == 0 {
		return 0, false
	}
	return cpuDelta / sysDelta * online * 100, true
}

// dockerMemoryUsed subtracts inactive file cache, matching `docker stats`. Without
// a cache key (cgroups lacking that stat), it falls back to raw usage.
func dockerMemoryUsed(m dockerMemory) uint64 {
	for _, key := range []string{"total_inactive_file", "inactive_file"} {
		if cache, ok := m.Stats[key]; ok {
			if cache >= m.Usage {
				return 0
			}
			return m.Usage - cache
		}
	}
	return m.Usage
}

// dockerCPULimit returns the CPU limit in cores; 0 when the container has no limit.
func dockerCPULimit(hc dockerHostConfig) float64 {
	if hc.NanoCpus > 0 {
		return float64(hc.NanoCpus) / 1e9
	}
	period := hc.CpuPeriod
	if period == 0 {
		period = defaultCFSPeriod
	}
	if hc.CpuQuota > 0 && period > 0 {
		return float64(hc.CpuQuota) / float64(period)
	}
	return 0
}

// dockerTarget is a container matching the lab filter.
type dockerTarget struct {
	id, name, service, origin string
}

// dockerMonitor maintains one follower (goroutine reading the stats stream) per
// matching container. Containers that disappear are released during sync.
type dockerMonitor struct {
	cli     *dockerClient
	err     error // unsupported DOCKER_HOST; reported on every sync
	project string
	prefix  string

	mu        sync.Mutex
	lifetime  context.Context // lives while Start runs; follower goroutines exit with it
	following map[string]*follower
}

// follower holds the latest state of a container; the goroutine writes, sync reads.
type follower struct {
	cancel  context.CancelFunc
	done    chan struct{} // closed when the goroutine exits
	mu      sync.Mutex
	current Container
}

func (f *follower) edit(fn func(*Container)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(&f.current)
}

func (f *follower) snapshot() Container {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.current
}

func (f *follower) finished() bool {
	select {
	case <-f.done:
		return true
	default:
		return false
	}
}

func (m *dockerMonitor) start(ctx context.Context) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lifetime = ctx
}

// stop cancels all active followers.
func (m *dockerMonitor) stop() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, f := range m.following {
		f.cancel()
		delete(m.following, id)
	}
}

// sync lists matching containers, starts followers for new ones, and drops
// disappeared ones. Returns nil on error so a transient failure does not wipe
// out the last known container list.
func (m *dockerMonitor) sync(ctx context.Context) ([]Container, error) {
	if m.err != nil {
		return nil, m.err
	}
	var list []dockerListItem
	if err := m.cli.get(ctx, "/containers/json", &list); err != nil {
		return nil, err
	}
	var found []dockerTarget
	for _, c := range list {
		if t, ok := m.matches(c); ok {
			found = append(found, t)
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.lifetime == nil {
		m.lifetime = context.Background()
	}
	alive := map[string]bool{}
	out := []Container{}
	for _, t := range found {
		alive[t.id] = true
		f := m.following[t.id]
		if f == nil || f.finished() {
			f = m.follow(t, f)
			m.following[t.id] = f
		}
		out = append(out, f.snapshot())
	}
	for id, f := range m.following {
		if !alive[id] {
			f.cancel()
			delete(m.following, id)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// matches decides whether the container belongs to the lab: by compose project or
// by name prefix (standalone containers such as k6 started via docker run).
func (m *dockerMonitor) matches(c dockerListItem) (dockerTarget, bool) {
	name := ""
	for _, n := range c.Names {
		// Links appear as "/parent/alias"; the primary name has no slash after the leading one.
		if t := strings.TrimPrefix(n, "/"); !strings.Contains(t, "/") {
			name = t
			break
		}
	}
	if m.project != "" && c.Labels["com.docker.compose.project"] == m.project {
		return dockerTarget{id: c.Id, name: name, service: c.Labels["com.docker.compose.service"], origin: "compose"}, true
	}
	if m.prefix != "" && name != "" && strings.HasPrefix(name, m.prefix) {
		return dockerTarget{id: c.Id, name: name, origin: "prefixo"}, true
	}
	return dockerTarget{}, false
}

// follow starts the tracking goroutine for a container. Called under m.mu.
func (m *dockerMonitor) follow(t dockerTarget, prev *follower) *follower {
	ctx, cancel := context.WithCancel(m.lifetime)
	f := &follower{
		cancel: cancel,
		done:   make(chan struct{}),
		current: Container{
			ID:      t.id[:min(12, len(t.id))],
			Name:    t.name,
			Service: t.service,
			Origin:  t.origin,
		},
	}
	if prev != nil {
		// A stream that dropped and reconnected should not zero CPU and memory before the next reading.
		f.current = prev.snapshot()
	}
	go func() {
		defer close(f.done)
		defer cancel()
		var insp dockerInspect
		if err := m.cli.get(ctx, "/containers/"+t.id+"/json", &insp); err == nil {
			f.edit(func(c *Container) {
				if insp.HostConfig.Memory > 0 {
					c.MemoryLimit = uint64(insp.HostConfig.Memory)
				}
				c.CPULimit = dockerCPULimit(insp.HostConfig)
			})
		}
		// Any stream error ends the goroutine; the next sync recreates the follower.
		_ = m.cli.stats(ctx, t.id, func(st dockerStats) {
			cpu, ok := dockerCPUPercent(st)
			mem := dockerMemoryUsed(st.MemoryStats)
			f.edit(func(c *Container) {
				if ok {
					c.CPUPercent = cpu
				}
				c.MemoryUsed = mem
				// Without a container limit, Docker reports host memory.
				if c.MemoryLimit == 0 {
					c.MemoryLimit = st.MemoryStats.Limit
				}
				if c.MemoryLimit > 0 {
					c.MemoryPercent = float64(mem) / float64(c.MemoryLimit) * 100
				}
			})
		})
	}()
	return f
}
