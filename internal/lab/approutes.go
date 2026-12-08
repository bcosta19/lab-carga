package lab

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"time"
)

// appRoutesFile is written by LabCargaServiceProvider (runtime/k6), installed in the
// project: one line per request while the file exists. The lab creates it when
// measurement starts and removes it at the end, so warmup is left out.
const appRoutesFile = "/tmp/lab-carga-rotas.jsonl"

// AppRoute is what the application measured for a Laravel route in a round.
type AppRoute struct {
	Route      string  `json:"rota"`
	Requests   int     `json:"req"`
	QueriesAvg float64 `json:"consultas_med"`
	QueriesMax int     `json:"consultas_max"`
	QueryMsAvg float64 `json:"consultas_ms_med"` // database time per request
	MemAvg     float64 `json:"memoria_med"`      // PHP peak memory per request (bytes)
	MemMax     float64 `json:"memoria_max"`
	// Optional: only from providers that record cpu_ms and duracao_ms. CPU is user + system
	// time of the PHP process in the request; DurationMsAvg, the wall time inside PHP.
	CPUMsAvg      float64 `json:"cpu_ms_med,omitempty"`
	CPUMsMax      float64 `json:"cpu_ms_max,omitempty"`
	CPUSecTotal   float64 `json:"cpu_s_total,omitempty"` // CPU of the requests that reported it
	DurationMsAvg float64 `json:"duracao_ms_med,omitempty"`
}

const (
	maxAppRoutes      = 30
	maxAppRoutesTrack = 500 // distinct routes; beyond that, grouped
	otherAppRoutes    = "(outras rotas)"
)

func (c *runRunner) startAppRoutes(ctx context.Context) {
	if _, err := c.outputFrom(ctx, "docker", c.compose("exec", "-T", c.svc("app"), "sh", "-c",
		": > "+appRoutesFile+" && chmod 666 "+appRoutesFile)...); err != nil {
		fmt.Fprintf(c.log, "aviso: não foi possível preparar %s no container da aplicação; sem consultas e memória por rota nesta rodada: %v\n", appRoutesFile, err)
	}
}

// collectAppRoutes reads and removes the requests recorded by the application and
// writes the summary per route. Without the provider in the project nothing is written.
func (c *runRunner) collectAppRoutes(ctx context.Context, file string) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	cmd := c.command(ctx, "docker", c.compose("exec", "-T", c.svc("app"), "sh", "-c",
		"cat "+appRoutesFile+" 2>/dev/null; rm -f "+appRoutesFile)...)
	cmd.Stdout = nil
	out, err := cmd.StdoutPipe()
	if err != nil {
		return
	}
	if err := cmd.Start(); err != nil {
		return
	}
	routes, err := aggregateAppRoutes(out)
	if err != nil {
		// Without closing the pipe, a large line blocks the command and Wait forever.
		out.Close()
		cmd.Process.Kill()
		cmd.Wait()
		fmt.Fprintf(c.log, "aviso: métricas por rota da aplicação incompletas: %v\n", err)
		return
	}
	cmd.Wait()
	if len(routes) == 0 {
		return
	}
	b, _ := json.MarshalIndent(routes, "", "  ")
	os.WriteFile(file, b, 0o644)
}

// aggregateAppRoutes sums the lines per route. With CPU data from the provider the heaviest
// CPU consumers come first (under saturation the k6 latency is mostly queueing, so it does
// not say which route burns CPU); otherwise, the heaviest in total queries.
func aggregateAppRoutes(r io.Reader) ([]AppRoute, error) {
	type accum struct {
		AppRoute
		queries, queryMs, mem, cpu, duration float64
		cpuN, durationN                      int
	}
	byRoute := map[string]*accum{}
	s := bufio.NewScanner(r)
	s.Buffer(make([]byte, 64<<10), 1<<20)
	for s.Scan() {
		var line struct {
			Route     string  `json:"rota"`
			Queries   int     `json:"consultas"`
			QueriesMs float64 `json:"consultas_ms"`
			Mem       float64 `json:"memoria"`
			// Pointers tell "absent" (old provider) from zero.
			CPUMs      *float64 `json:"cpu_ms"`
			DurationMs *float64 `json:"duracao_ms"`
		}
		if json.Unmarshal(s.Bytes(), &line) != nil || line.Route == "" {
			continue
		}
		name := truncate(line.Route, 200)
		if byRoute[name] == nil && len(byRoute) >= maxAppRoutesTrack {
			name = otherAppRoutes
		}
		a := byRoute[name]
		if a == nil {
			a = &accum{AppRoute: AppRoute{Route: name}}
			byRoute[name] = a
		}
		a.Requests++
		a.queries += float64(line.Queries)
		a.queryMs += line.QueriesMs
		a.mem += line.Mem
		a.QueriesMax = max(a.QueriesMax, line.Queries)
		a.MemMax = max(a.MemMax, line.Mem)
		if line.CPUMs != nil {
			a.cpuN++
			a.cpu += *line.CPUMs
			a.CPUMsMax = max(a.CPUMsMax, *line.CPUMs)
		}
		if line.DurationMs != nil {
			a.durationN++
			a.duration += *line.DurationMs
		}
	}
	if err := s.Err(); err != nil {
		return nil, err
	}
	routes := make([]AppRoute, 0, len(byRoute))
	hasCPU := false
	for _, a := range byRoute {
		n := float64(a.Requests)
		a.QueriesAvg, a.QueryMsAvg, a.MemAvg = a.queries/n, a.queryMs/n, a.mem/n
		if a.cpuN > 0 {
			hasCPU = true
			a.CPUMsAvg, a.CPUSecTotal = a.cpu/float64(a.cpuN), a.cpu/1000
		}
		if a.durationN > 0 {
			a.DurationMsAvg = a.duration / float64(a.durationN)
		}
		routes = append(routes, a.AppRoute)
	}
	sort.Slice(routes, func(i, j int) bool {
		if hasCPU && routes[i].CPUSecTotal != routes[j].CPUSecTotal {
			return routes[i].CPUSecTotal > routes[j].CPUSecTotal
		}
		ti, tj := routes[i].QueriesAvg*float64(routes[i].Requests), routes[j].QueriesAvg*float64(routes[j].Requests)
		if ti != tj {
			return ti > tj
		}
		return routes[i].Route < routes[j].Route
	})
	return routes[:min(len(routes), maxAppRoutes)], nil
}

func readAppRoutes(file string) []AppRoute {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	var routes []AppRoute
	if json.Unmarshal(b, &routes) != nil {
		return nil
	}
	return routes
}
