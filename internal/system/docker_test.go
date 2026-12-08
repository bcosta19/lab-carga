package system

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestDockerCPUPercent(t *testing.T) {
	var st dockerStats
	if err := json.Unmarshal([]byte(`{
		"cpu_stats":{"cpu_usage":{"total_usage":200000000},"system_cpu_usage":1000000000000,"online_cpus":4},
		"precpu_stats":{"cpu_usage":{"total_usage":100000000},"system_cpu_usage":999000000000}
	}`), &st); err != nil {
		t.Fatal(err)
	}
	got, ok := dockerCPUPercent(st)
	if !ok || !near(got, 40) {
		t.Errorf("dockerCPUPercent = %v, %v; quer 40, true", got, ok)
	}

	// First stream reading: zero precpu, no baseline for comparison.
	var first dockerStats
	if _, ok := dockerCPUPercent(first); ok {
		t.Error("primeira leitura não deveria ter percentual")
	}
}

func TestDockerMemoryUsed(t *testing.T) {
	withTotal := dockerMemory{Usage: 500, Stats: map[string]uint64{"total_inactive_file": 100, "inactive_file": 50}}
	if got := dockerMemoryUsed(withTotal); got != 400 {
		t.Errorf("dockerMemoryUsed com total_inactive_file = %d, quer 400", got)
	}
	v2 := dockerMemory{Usage: 500, Stats: map[string]uint64{"inactive_file": 50}}
	if got := dockerMemoryUsed(v2); got != 450 {
		t.Errorf("dockerMemoryUsed com inactive_file = %d, quer 450", got)
	}
	// Cache larger than usage must not underflow.
	overflow := dockerMemory{Usage: 10, Stats: map[string]uint64{"inactive_file": 50}}
	if got := dockerMemoryUsed(overflow); got != 0 {
		t.Errorf("dockerMemoryUsed com cache maior = %d, quer 0", got)
	}
	if got := dockerMemoryUsed(dockerMemory{Usage: 300}); got != 300 {
		t.Errorf("dockerMemoryUsed sem estatísticas = %d, quer 300", got)
	}
}

func TestDockerCPULimit(t *testing.T) {
	cases := []struct {
		name string
		hc   dockerHostConfig
		want float64
	}{
		{"sem limite", dockerHostConfig{}, 0},
		{"nano cpus", dockerHostConfig{NanoCpus: 1500000000}, 1.5},
		{"quota com período padrão", dockerHostConfig{CpuQuota: 200000}, 2},
		{"quota com período explícito", dockerHostConfig{CpuQuota: 50000, CpuPeriod: 100000}, 0.5},
	}
	for _, c := range cases {
		if got := dockerCPULimit(c.hc); !near(got, c.want) {
			t.Errorf("%s: dockerCPULimit = %v, quer %v", c.name, got, c.want)
		}
	}
}

func TestDockerHostUnsupported(t *testing.T) {
	m := newDockerMonitor("tcp://127.0.0.1:2375", "lab", "")
	if _, err := m.sync(context.Background()); err == nil {
		t.Error("DOCKER_HOST tcp:// deveria gerar erro")
	}
}

// fakeDocker serves /containers/json with an adjustable list and returns a
// single-reading stats stream, enough for the follower to populate CPU and memory.
type fakeDocker struct {
	mu   sync.Mutex
	list string
}

const idA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
const idB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
const idC = "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
const idD = "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"

func (f *fakeDocker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/containers/json":
		f.mu.Lock()
		defer f.mu.Unlock()
		w.Write([]byte(f.list))
	case strings.HasSuffix(r.URL.Path, "/stats"):
		w.Write([]byte(`{
			"cpu_stats":{"cpu_usage":{"total_usage":200000000},"system_cpu_usage":1000000000000,"online_cpus":4},
			"precpu_stats":{"cpu_usage":{"total_usage":100000000},"system_cpu_usage":999000000000},
			"memory_stats":{"usage":536870912,"limit":2147483648,"stats":{"inactive_file":16777216}}
		}`))
	case strings.HasSuffix(r.URL.Path, "/json"):
		w.Write([]byte(`{"HostConfig":{"Memory":1073741824,"NanoCpus":2000000000}}`))
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeDocker) set(list string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.list = list
}

func TestSyncFiltersAndFollows(t *testing.T) {
	fake := &fakeDocker{list: `[
		{"Id":"` + idA + `","Names":["/lab-k6-123"],"Labels":{}},
		{"Id":"` + idB + `","Names":["/lab-web-1"],"Labels":{"com.docker.compose.project":"lab","com.docker.compose.service":"web"}},
		{"Id":"` + idC + `","Names":["/outro"],"Labels":{}},
		{"Id":"` + idD + `","Names":["/lab-db-1"],"Labels":{"com.docker.compose.project":"outro"}}
	]`}
	srv := httptest.NewServer(fake)
	defer srv.Close()

	m := &dockerMonitor{
		cli:       &dockerClient{http: srv.Client(), base: srv.URL},
		project:   "lab",
		prefix:    "lab-k6-",
		following: map[string]*follower{},
	}
	defer m.stop()

	list, err := m.sync(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("achou %d containers, quer 2: %+v", len(list), list)
	}
	if list[0].Name != "lab-k6-123" || list[0].Origin != "prefixo" || list[0].ID != idA[:12] {
		t.Errorf("container do k6 = %+v", list[0])
	}
	if list[1].Name != "lab-web-1" || list[1].Origin != "compose" || list[1].Service != "web" {
		t.Errorf("container do compose = %+v", list[1])
	}

	// Wait for the follower to populate CPU, limit, and memory.
	ok := false
	for i := 0; i < 100 && !ok; i++ {
		list, _ = m.sync(context.Background())
		for _, c := range list {
			if c.Name == "lab-web-1" && near(c.CPUPercent, 40) && c.CPULimit == 2 &&
				c.MemoryLimit == 1073741824 && c.MemoryUsed == 520093696 {
				ok = true
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !ok {
		t.Fatalf("acompanhamento não preencheu estatísticas: %+v", list)
	}

	// Disappeared container leaves both the list and the followers map.
	fake.set("[]")
	list, err = m.sync(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if list == nil || len(list) != 0 {
		t.Errorf("sem containers, lista = %#v; quer []", list)
	}
	m.mu.Lock()
	n := len(m.following)
	m.mu.Unlock()
	if n != 0 {
		t.Errorf("acompanhamentos restantes = %d, quer 0", n)
	}
}
