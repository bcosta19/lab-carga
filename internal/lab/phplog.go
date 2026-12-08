package lab

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// PHPReport sums up, for one round, what the PHP processes logged that explains failures
// and slowness: fatal errors, processes PHP-FPM killed mid-request and the call stacks of
// requests that went past the slow-request threshold.
type PHPReport struct {
	Fatal  []NameCount `json:"fatais,omitempty"`
	Killed []NameCount `json:"encerrados,omitempty"`
	Slow   []SlowStack `json:"lentas,omitempty"`
}

// SlowStack groups the stack records of slow requests that stopped at the same point of
// the application.
type SlowStack struct {
	Request string `json:"requisicao"`
	// Source: "aplicacao" (lab-carga.requisicao-lenta line of the provider) or "php-fpm" (slowlog).
	Source    string  `json:"origem"`
	Records   int     `json:"registros"`
	Processes int     `json:"processos"`
	MaxSec    float64 `json:"segundos_max"`
	// CPUMs: CPU used by the slowest record's request so far (only the provider measures it).
	CPUMs float64 `json:"cpu_ms,omitempty"`
	// AppFrames: the frames in the project's own code (app/, routes/...), innermost first.
	AppFrames []string `json:"trechos_app,omitempty"`
	Frames    []string `json:"pilha"`
	// Cycle: length of a sequence of calls that repeats at least twice in the stack, a sign
	// of unbounded recursion; CycleFrames are its frames in the project's own code.
	Cycle       int      `json:"ciclo,omitempty"`
	CycleFrames []string `json:"ciclo_trechos,omitempty"`
}

const (
	// slowStackFrames bounds the frames kept per group: enough to see the cycle of a recursion.
	slowStackFrames = 40
	slowStackGroups = 6
	// appRoot is where the lab and the usual Laravel images keep the code.
	appRoot = "/var/www/html/"
	// slowRequestMarker prefixes the line the LabCargaServiceProvider writes for a slow request.
	slowRequestMarker = "lab-carga.requisicao-lenta "
)

var (
	rePHPFatal   = regexp.MustCompile(`PHP (Fatal error|Parse error|Recoverable fatal error):\s+(.+)$`)
	reAllocBytes = regexp.MustCompile(` \(tried to allocate \d+ bytes\)`)
	reFPMTimeout = regexp.MustCompile(`child (\d+), script '[^']*' \(request: "([^"]*)"\) execution timed out \(([\d.]+) sec\)`)
	reFPMSignal  = regexp.MustCompile(`child \d+ exited on signal (\d+)( \(SIG\w+\))?`)
	reFPMSlow    = regexp.MustCompile(`child (\d+), script '[^']*' \(request: "([^"]*)"\) executing too slow \(([\d.]+) sec\)`)
	reSlowlogPID = regexp.MustCompile(`\[pool \S+\] pid (\d+)\s*$`)
	reSlowFrame  = regexp.MustCompile(`^\[0x[0-9a-f]+\] (.+)$`)
)

// parsePHPLog reads the round's application log ("docker compose logs" of the PHP
// services) and returns nil when nothing relevant was logged.
func parsePHPLog(r io.Reader) *PHPReport {
	fatal, killed := map[string]int{}, map[string]int{}
	type group struct {
		SlowStack
		pids    map[string]bool
		slowest float64
	}
	groups := map[string]*group{}
	var order []string
	// slowlog: the master warns "child N ... executing too slow" and then writes the
	// stack under "[pool www] pid N"; the warning names the request.
	pending := map[string][2]string{} // pid → request, seconds
	var blockPID string
	var block []string
	add := func(source, request, pid string, sec, cpu float64, frames []string) {
		frames = cleanFrames(frames)
		if len(frames) == 0 {
			return
		}
		app := uniqueStrings(appFrames(frames))
		cycle, start := stackCycle(frames)
		var cycleApp []string
		if cycle > 0 {
			cycleApp = uniqueStrings(appFrames(frames[start : start+cycle]))
		}
		// A recursion is caught at a different depth each time: what identifies it is the
		// set of calls in the cycle, not the frames on top.
		sig := app[:min(len(app), 5)]
		if len(cycleApp) > 0 {
			sig = slices.Sorted(slices.Values(cycleApp))
		} else if len(app) == 0 {
			sig = frames[:min(len(frames), 5)]
		}
		key := source + "|" + request + "|" + strings.Join(sig, "|")
		g := groups[key]
		if g == nil {
			g = &group{SlowStack: SlowStack{Request: request, Source: source}, pids: map[string]bool{}, slowest: -1}
			groups[key] = g
			order = append(order, key)
		}
		g.Records++
		g.pids[pid] = true
		g.MaxSec = max(g.MaxSec, sec)
		if sec > g.slowest {
			g.slowest, g.CPUMs = sec, cpu
			g.Frames = frames[:min(len(frames), slowStackFrames)]
			g.AppFrames = app[:min(len(app), 10)]
			g.Cycle, g.CycleFrames = cycle, cycleApp
		}
	}
	flush := func() {
		if blockPID == "" {
			return
		}
		req, sec := "", 0.0
		if p, ok := pending[blockPID]; ok {
			req = p[0]
			sec, _ = strconv.ParseFloat(p[1], 64)
		}
		add("php-fpm", req, blockPID, sec, 0, block)
		blockPID, block = "", nil
	}

	handle := func(line string) {
		if blockPID != "" {
			if m := reSlowFrame.FindStringSubmatch(line); m != nil {
				block = append(block, m[1])
				return
			}
			if strings.HasPrefix(line, "script_filename = ") {
				return
			}
			flush()
		}
		if m := rePHPFatal.FindStringSubmatch(line); m != nil {
			msg := reAllocBytes.ReplaceAllString(strings.ReplaceAll(m[2], appRoot, ""), "")
			msg = reSingleQuoted.ReplaceAllString(msg, "?")
			msg = reDoubleQuoted.ReplaceAllString(msg, "?")
			fatal[m[1]+": "+strings.TrimSpace(msg)]++
		} else if m := reFPMTimeout.FindStringSubmatch(line); m != nil {
			killed[fmt.Sprintf("%q passou do tempo máximo e foi encerrado", m[2])]++
		} else if m := reFPMSignal.FindStringSubmatch(line); m != nil {
			killed["processo encerrado pelo sinal "+m[1]+m[2]]++
		} else if m := reFPMSlow.FindStringSubmatch(line); m != nil {
			pending[m[1]] = [2]string{m[2], m[3]}
		} else if m := reSlowlogPID.FindStringSubmatch(line); m != nil {
			blockPID = m[1]
		} else if i := strings.Index(line, slowRequestMarker); i >= 0 {
			var v struct {
				PID     int      `json:"pid"`
				Seconds float64  `json:"segundos"`
				CPUMs   float64  `json:"cpu_ms"`
				Method  string   `json:"metodo"`
				Path    string   `json:"caminho"`
				Stack   []string `json:"pilha"`
			}
			if json.Unmarshal([]byte(line[i+len(slowRequestMarker):]), &v) == nil {
				add("aplicacao", strings.TrimSpace(v.Method+" "+v.Path), strconv.Itoa(v.PID), v.Seconds, v.CPUMs, v.Stack)
			}
		}
	}
	br := bufio.NewReaderSize(r, 64<<10)
	for {
		raw, err := br.ReadString('\n')
		handle(strings.TrimRight(composePrefix.ReplaceAllString(strings.TrimRight(raw, "\r\n"), ""), " "))
		if err != nil {
			break
		}
	}
	flush()

	if len(fatal) == 0 && len(killed) == 0 && len(groups) == 0 {
		return nil
	}
	rep := &PHPReport{Fatal: rankCounts(fatal, 5), Killed: rankCounts(killed, 5)}
	for _, k := range order {
		g := groups[k]
		g.Processes = len(g.pids)
		rep.Slow = append(rep.Slow, g.SlowStack)
	}
	// Recursion first (almost certainly a bug), then the groups that held processes longest.
	sort.SliceStable(rep.Slow, func(i, j int) bool {
		a, b := rep.Slow[i], rep.Slow[j]
		if (a.Cycle > 0) != (b.Cycle > 0) {
			return a.Cycle > 0
		}
		return a.MaxSec*float64(a.Processes) > b.MaxSec*float64(b.Processes)
	})
	rep.Slow = rep.Slow[:min(len(rep.Slow), slowStackGroups)]
	return rep
}

// rankCounts is sortCounts with ties broken by name, so the report does not change
// between generations of the same run.
func rankCounts(m map[string]int, limit int) []NameCount {
	l := make([]NameCount, 0, len(m))
	for k, v := range m {
		l = append(l, NameCount{k, v})
	}
	sort.Slice(l, func(i, j int) bool {
		if l[i].N != l[j].N {
			return l[i].N > l[j].N
		}
		return l[i].Name < l[j].Name
	})
	return l[:min(len(l), limit)]
}

// cleanFrames drops the lab's own frames (the provider's alarm handler) and the code root.
func cleanFrames(frames []string) []string {
	out := make([]string, 0, len(frames))
	for _, f := range frames {
		if strings.Contains(f, "LabCargaServiceProvider") {
			continue
		}
		out = append(out, strings.ReplaceAll(f, appRoot, ""))
	}
	return out
}

// appFrames keeps the frames that run in the project's code rather than in vendor/.
func appFrames(frames []string) []string {
	var out []string
	for _, f := range frames {
		if (strings.Contains(f, "app/") || strings.Contains(f, "routes/") || strings.Contains(f, "App\\")) && !strings.Contains(f, "vendor/") {
			out = append(out, f)
		}
	}
	return out
}

// uniqueStrings keeps the first occurrence of each value, in order.
func uniqueStrings(list []string) []string {
	seen := make(map[string]bool, len(list))
	out := list[:0:0]
	for _, s := range list {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// stackCycle finds a recursion that does not end: the shortest sequence of frames that
// repeats back to back, at least twice (three times for a function calling itself), all
// the way to the end of the captured stack. A recursion that ends shows the outer frames
// (controller, kernel, index.php) below it; one that never ends fills the stack until
// the capture limit cuts it. It returns the length and where it starts, or 0, 0.
func stackCycle(frames []string) (int, int) {
	for n := 1; n <= len(frames)/2; n++ {
		need := 2 * n
		if n == 1 {
			need = 3
		}
		for start := 0; start+need <= len(frames); start++ {
			repeats := true
			for i := start; i+n < len(frames); i++ {
				if frames[i] != frames[i+n] {
					repeats = false
					break
				}
			}
			if repeats {
				return n, start
			}
		}
	}
	return 0, 0
}

// readPHPLog summarizes the round's application log saved by saveRoundLog.
func readPHPLog(file string) *PHPReport {
	// The saved text is bounded for readers; the structured summary consumes the
	// entire stream before that bound so an error in the omitted middle survives.
	if base, ok := strings.CutSuffix(file, "-app.log"); ok {
		if b, err := os.ReadFile(base + "-php.json"); err == nil {
			var report *PHPReport
			if json.Unmarshal(b, &report) == nil {
				return report
			}
		}
	}
	f, err := os.Open(file)
	if err != nil {
		return nil
	}
	defer f.Close()
	return parsePHPLog(f)
}

// saveRoundLog saves the application log of the round (from the start of the measurement):
// the run's app.log covers the whole test and does not say which level an error belongs to.
func (c *runRunner) saveRoundLog(ctx context.Context, base string) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	since := c.measureStart.UTC().Format(time.RFC3339)
	args := append([]string{"logs", "--no-color", "--since", since, c.svc("app")}, c.backgroundServices()...)
	cmd := c.command(ctx, "docker", c.compose(args...)...)
	cmd.Stdout = nil
	pipe, err := cmd.StdoutPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		c.recordCollection("app_log", "erro", "Não foi possível consultar o log da aplicação.")
		return
	}
	reader, writer := io.Pipe()
	parsed := make(chan *PHPReport, 1)
	go func() {
		parsed <- parsePHPLog(reader)
		reader.Close()
	}()
	out, readErr := filterAppLog(io.TeeReader(pipe, writer))
	writer.Close()
	report := <-parsed
	waitErr := cmd.Wait()
	writeErr := os.WriteFile(filepath.Join(c.outDir, base+"-app.log"), []byte(out), 0o644)
	summary, summaryErr := json.Marshal(report)
	if summaryErr == nil {
		summaryErr = os.WriteFile(filepath.Join(c.outDir, base+"-php.json"), summary, 0o644)
	}
	if readErr != nil || waitErr != nil || writeErr != nil || summaryErr != nil {
		c.recordCollection("app_log", "erro", "O log da aplicação pode estar incompleto; houve falha na leitura ou gravação.")
		return
	}
	c.recordCollection("app_log", "ok", "")
}
