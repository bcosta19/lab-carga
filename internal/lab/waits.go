package lab

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// What the database and the PHP processes were waiting for during the round. The k6
// times say that a request was slow; these samples say where it was stuck.

const (
	dbWaitsHeader = "hora\tpid\testado\tespera_tipo\tespera\tconsulta_s\ttransacao_s\tbloqueadores\tconsulta"
	stuckHeader   = "hora\tpid\tmetodo\turi\tduracao_s\testado\twchan\tsyscall\tcpu_ms"
	// waitSampleEvery: one docker exec every few seconds costs the database almost nothing
	// and still catches waits long enough to matter.
	waitSampleEvery = 5 * time.Second
)

// Sessions that were waiting for a lock, running a statement for more than 5 s or idle
// inside an open transaction for more than 3 s (holding its locks).
const pgWaitsSQL = `SELECT to_char(now(), 'HH24:MI:SS'), a.pid, a.state, coalesce(a.wait_event_type, ''), coalesce(a.wait_event, ''),
 round(extract(epoch FROM now() - a.query_start)::numeric, 1), round(coalesce(extract(epoch FROM now() - a.xact_start), 0)::numeric, 1),
 cardinality(pg_blocking_pids(a.pid)), regexp_replace(a.query, '\s+', ' ', 'g')
FROM pg_stat_activity a
WHERE a.datname = current_database() AND a.pid <> pg_backend_pid() AND a.backend_type = 'client backend'
 AND (a.wait_event_type = 'Lock'
  OR (a.state = 'active' AND now() - a.query_start > interval '5 seconds')
  OR (a.state LIKE 'idle in transaction%' AND now() - a.state_change > interval '3 seconds'))`

const mysqlWaitsSQL = `SELECT DATE_FORMAT(NOW(), '%H:%i:%s'), ID, COMMAND, IFNULL(STATE, ''), '', TIME, 0, 0,
 REPLACE(REPLACE(REPLACE(IFNULL(INFO, ''), '\t', ' '), '\n', ' '), '\r', ' ')
FROM information_schema.PROCESSLIST
WHERE DB = 'app' AND COMMAND NOT IN ('Sleep', 'Daemon') AND ID <> CONNECTION_ID() AND (TIME >= 5 OR STATE LIKE '%lock%')`

// sampleDBWaits persists normalized statements only; literals never enter the TSV.
func (c *runRunner) sampleDBWaits(ctx context.Context, file string) {
	var rows []string
	var err error
	if c.isMySQLDB() {
		err = c.mysql(ctx, mysqlWaitsSQL, func(l string) { rows = append(rows, l) })
	} else {
		var out string
		out, err = c.psql(ctx, "app", pgWaitsSQL)
		for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
			if l != "" {
				rows = append(rows, l)
			}
		}
	}
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		c.recordCollection("banco_esperas", "erro", "Não foi possível consultar as sessões do banco.")
		return
	}
	var normalized []string
	for _, row := range rows {
		cols := strings.SplitN(row, "\t", 9)
		if len(cols) != 9 {
			c.recordCollection("banco_esperas", "erro", "O banco retornou uma amostra de espera inválida.")
			continue
		}
		if c.isMySQLDB() {
			cols[8] = mysqlUnescape(cols[8])
		}
		cols[8] = truncate(queryPattern(cols[8]), 400)
		normalized = append(normalized, strings.Join(cols, "\t"))
	}
	if appendRows(file, dbWaitsHeader, normalized) != nil {
		c.recordCollection("banco_esperas", "erro", "Não foi possível gravar as esperas do banco.")
		return
	}
	c.recordCollection("banco_esperas", "ok", "")
}

func appendRows(file, header string, rows []string) error {
	_, err := os.Stat(file)
	f, ferr := os.OpenFile(file, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if ferr != nil {
		return ferr
	}
	defer f.Close()
	if os.IsNotExist(err) {
		if _, err := fmt.Fprintln(f, header); err != nil {
			return err
		}
	}
	for _, r := range rows {
		if _, err := fmt.Fprintln(f, r); err != nil {
			return err
		}
	}
	return nil
}

var reDBLogWait = regexp.MustCompile(`(still waiting for \w+Lock|acquired \w+Lock|deadlock detected|canceling statement due to (?:lock|statement) timeout)`)

// collectDBLog keeps the PostgreSQL log lines about locks of the measured window
// (log_lock_waits reports waits longer than deadlock_timeout, 1 s by default).
func (c *runRunner) collectDBLog(ctx context.Context, file string) {
	if c.isMySQLDB() {
		c.recordCollection("banco_log", "indisponivel", "A coleta de eventos de lock pelo log é compatível apenas com PostgreSQL; as sessões MySQL são amostradas separadamente.")
		return
	}
	if c.measureStart.IsZero() {
		c.recordCollection("banco_log", "indisponivel", "A janela medida não foi iniciada.")
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	since := c.measureStart.UTC().Format(time.RFC3339)
	out, err := c.outputFrom(ctx, "docker", c.compose("logs", "--no-color", "--no-log-prefix", "--since", since, c.svc("db"))...)
	if err != nil {
		c.recordCollection("banco_log", "erro", "Não foi possível consultar o log de locks do PostgreSQL.")
		return
	}
	var keep []string
	for _, l := range strings.Split(out, "\n") {
		if reDBLogWait.MatchString(l) {
			keep = append(keep, truncate(l, 600))
		}
	}
	if err := os.WriteFile(file, []byte(strings.Join(keep[:min(len(keep), 2000)], "\n")), 0o644); err != nil {
		c.recordCollection("banco_log", "erro", "Não foi possível gravar o log de locks do PostgreSQL.")
		return
	}
	c.recordCollection("banco_log", "ok", "")
}

// DBWaitReport sums up the sessions caught waiting during the round.
type DBWaitReport struct {
	Samples     int         `json:"amostras"`
	Lock        int         `json:"lock"`
	Long        int         `json:"longas"`
	IdleInTx    int         `json:"ociosas_em_transacao"`
	MaxQuerySec float64     `json:"consulta_s_max"`
	Queries     []NameCount `json:"consultas,omitempty"` // normalized statement → samples
	Log         []NameCount `json:"log,omitempty"`       // lock events in the database log
}

var reDBLogKind = regexp.MustCompile(`(still waiting for \w+Lock|deadlock detected|canceling statement due to (?:lock|statement) timeout)`)

func readDBWaits(waitsFile, logFile string) *DBWaitReport {
	r := &DBWaitReport{}
	queries := map[string]int{}
	if f, err := os.Open(waitsFile); err == nil {
		s := bufio.NewScanner(f)
		s.Buffer(make([]byte, 64<<10), 1<<20)
		for s.Scan() {
			cols := strings.Split(s.Text(), "\t")
			if len(cols) < 9 || cols[0] == "hora" {
				continue
			}
			r.Samples++
			state, waitType, wait := cols[2], cols[3], cols[4]
			sec, _ := strconv.ParseFloat(cols[5], 64)
			switch {
			case strings.EqualFold(waitType, "Lock") || strings.Contains(strings.ToLower(waitType+" "+wait+" "+state), "lock"):
				r.Lock++
			case strings.HasPrefix(state, "idle in transaction"):
				r.IdleInTx++
			default:
				r.Long++
				r.MaxQuerySec = max(r.MaxQuerySec, sec)
			}
			if q := strings.Join(cols[8:], " "); strings.TrimSpace(q) != "" {
				queries[truncate(queryPattern(q), 300)]++
			}
		}
		f.Close()
	}
	logs := map[string]int{}
	if b, err := os.ReadFile(logFile); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if m := reDBLogKind.FindString(l); m != "" {
				logs[m]++
			}
		}
	}
	if r.Samples == 0 && len(logs) == 0 {
		return nil
	}
	r.Queries, r.Log = rankCounts(queries, 5), rankCounts(logs, 5)
	return r
}

// stuckThreshold: a request running for longer than the slow-request threshold.
func (c *runRunner) stuckThreshold() time.Duration {
	return time.Duration(c.p.SlowSeconds()) * time.Second
}

// inspectStuck reads, for each PHP-FPM process stuck in a request (from the status JSON
// just sampled), what the kernel says it is doing: running, or waiting in which system
// call. A process stuck without using CPU waits for something outside PHP (database,
// network, lock); one burning CPU is in a loop.
func (c *runRunner) inspectStuck(ctx context.Context, status []byte, file string) {
	var st struct {
		Processes []struct {
			PID      int     `json:"pid"`
			State    string  `json:"state"`
			Duration float64 `json:"request duration"` // µs
			Method   string  `json:"request method"`
			URI      string  `json:"request uri"`
		} `json:"processes"`
	}
	if json.Unmarshal(status, &st) != nil || st.Processes == nil {
		c.recordCollection("php_status", "erro", "O status detalhado do PHP-FPM está ausente ou inválido.")
		return
	}
	c.recordCollection("php_status", "ok", "")
	limit := float64(c.stuckThreshold().Microseconds())
	type proc struct{ method, uri, sec string }
	stuck := map[string]proc{}
	var pids []string
	for _, p := range st.Processes {
		if p.State == "Running" && p.Duration >= limit {
			pid := strconv.Itoa(p.PID)
			stuck[pid] = proc{p.Method, p.URI, strconv.FormatFloat(p.Duration/1e6, 'f', 1, 64)}
			pids = append(pids, pid)
		}
	}
	if len(pids) == 0 {
		c.recordCollection("php_kernel", "indisponivel", "Não houve requisição longa no status do PHP-FPM para inspecionar o kernel.")
		return
	}
	// One exec for all of them. The fields of /proc/<pid>/stat after the command name:
	// state is the 1st, utime the 12th and stime the 13th (clock ticks).
	script := `hz=$(getconf CLK_TCK 2>/dev/null); arch=$(uname -m); for p in "$@"; do ` +
		`if [ ! -d /proc/self ]; then printf '%s\tindisponivel\tindisponivel\tindisponivel\tindisponivel\n' "$p"; continue; fi; ` +
		`if [ ! -d /proc/$p ]; then continue; fi; ` +
		`s=$(cut -d' ' -f1 /proc/$p/syscall 2>/dev/null) || s=indisponivel; ` +
		`w=$(cat /proc/$p/wchan 2>/dev/null) || w=indisponivel; ` +
		`v=$(cat /proc/$p/stat 2>/dev/null); v=${v##*) }; set -- $v; cpu=indisponivel; ` +
		`if [ "$hz" -gt 0 ] 2>/dev/null && [ "$#" -ge 13 ]; then cpu=$(( (${12} + ${13}) * 1000 / hz )); fi; ` +
		`printf '%s\t%s\t%s\t%s:%s\t%s\n' "$p" "${1:-indisponivel}" "$w" "$arch" "$s" "$cpu"; done`
	args := append([]string{"exec", "-T", c.svc("app"), "sh", "-c", script, "sh"}, pids...)
	out, err := exec.CommandContext(ctx, "docker", c.compose(args...)...).Output()
	if err != nil {
		if ctx.Err() == nil {
			c.recordCollection("php_kernel", "erro", "Não foi possível consultar os processos PHP no kernel.")
		}
		return
	}
	now := time.Now().Format("15:04:05")
	var rows []string
	unavailable := false
	for _, l := range strings.Split(strings.TrimRight(string(out), "\r\n"), "\n") {
		f := strings.Split(l, "\t")
		if len(f) != 5 {
			if strings.TrimSpace(l) != "" {
				unavailable = true
			}
			continue
		}
		p, ok := stuck[f[0]]
		if !ok {
			continue
		}
		if f[1] == "" || f[1] == "indisponivel" || f[2] == "indisponivel" || f[3] == "" || strings.HasSuffix(f[3], "indisponivel") || f[4] == "" || f[4] == "indisponivel" {
			unavailable = true
		}
		rows = append(rows, strings.Join([]string{now, f[0], p.method, p.uri, p.sec, f[1], f[2], f[3], f[4]}, "\t"))
	}
	if appendRows(file, stuckHeader, rows) != nil {
		c.recordCollection("php_kernel", "erro", "Não foi possível gravar as amostras do kernel.")
		return
	}
	switch {
	case unavailable:
		c.recordCollection("php_kernel", "erro", "O kernel não disponibilizou todos os dados de /proc; CPU e syscall não podem ser inferidas dos campos ausentes.")
	case len(rows) == 0:
		c.recordCollection("php_kernel", "indisponivel", "Os processos terminaram antes da leitura de /proc.")
	default:
		c.recordCollection("php_kernel", "ok", "")
	}
}

// StuckReport sums up the PHP processes caught stuck in a request.
type StuckReport struct {
	Processes int     `json:"processos"`
	MaxSec    float64 `json:"segundos_max"`
	// WithoutCPU: processes whose CPU barely moved between samples, so they were waiting.
	WithoutCPU int         `json:"sem_cpu"`
	States     []NameCount `json:"estados"`
	Requests   []NameCount `json:"requisicoes,omitempty"`
}

// x86_64 system calls a stuck PHP process usually sits in.
var syscallNames = map[string]string{
	"0": "read", "1": "write", "7": "poll", "17": "pread64", "23": "select", "35": "nanosleep", "42": "connect",
	"43": "accept", "44": "sendto", "45": "recvfrom", "47": "recvmsg", "61": "wait4", "72": "fcntl", "73": "flock",
	"202": "futex", "219": "restart_syscall", "230": "clock_nanosleep", "232": "epoll_wait", "270": "pselect6",
	"271": "ppoll", "281": "epoll_pwait",
}

// stuckState describes what the process was doing in terms the report can act on.
func stuckState(syscall, wchan string) string {
	arch, call, prefixed := strings.Cut(syscall, ":")
	if prefixed {
		syscall = call
	}
	if syscall == "" || syscall == "indisponivel" {
		return "estado do kernel indisponível"
	}
	if syscall == "running" {
		return "fora de syscall (processo em execução)"
	}
	if syscall == "-1" {
		return "fora de syscall (uso de CPU não confirmado)"
	}
	if prefixed && arch != "x86_64" {
		return "syscall " + syscall + " (" + arch + "), canal " + wchan
	}
	name := syscallNames[syscall]
	if name == "" {
		name = "syscall " + syscall
	}
	switch name {
	case "read", "pread64", "recvfrom", "recvmsg", "poll", "select", "pselect6", "ppoll", "epoll_wait", "epoll_pwait", "connect", "sendto", "write":
		return "esperando rede ou arquivo (" + name + ")"
	case "futex", "flock", "fcntl":
		return "esperando uma trava (" + name + ")"
	case "nanosleep", "clock_nanosleep", "restart_syscall":
		return "dormindo (" + name + ")"
	}
	if wchan != "" && wchan != "0" {
		return name + " em " + wchan
	}
	return name
}

func readStuck(file string) *StuckReport {
	f, err := os.Open(file)
	if err != nil {
		return nil
	}
	defer f.Close()
	type track struct {
		firstSec, lastSec, firstCPU, lastCPU float64
		samples                              int
		cpuKnown                             bool
	}
	byPID := map[string]*track{}
	states, requests := map[string]int{}, map[string]int{}
	r := &StuckReport{}
	s := bufio.NewScanner(f)
	for s.Scan() {
		c := strings.Split(s.Text(), "\t")
		if len(c) != 9 || c[0] == "hora" {
			continue
		}
		sec, _ := strconv.ParseFloat(c[4], 64)
		cpu, cpuErr := strconv.ParseFloat(c[8], 64)
		// The PID is reused when PHP-FPM recycles processes: the request URI separates them.
		key := c[1] + " " + c[2] + " " + c[3]
		t := byPID[key]
		if t == nil {
			t = &track{firstSec: sec, firstCPU: cpu, cpuKnown: cpuErr == nil}
			byPID[key] = t
			requests[strings.TrimSpace(c[2]+" "+c[3])]++
		}
		if sec < t.lastSec { // a new request in the same process
			t.firstSec, t.firstCPU = sec, cpu
		}
		t.cpuKnown = t.cpuKnown && cpuErr == nil
		t.lastSec, t.lastCPU = sec, cpu
		t.samples++
		r.MaxSec = max(r.MaxSec, sec)
		states[stuckState(c[7], c[6])]++
	}
	if len(byPID) == 0 {
		return nil
	}
	r.Processes = len(byPID)
	for _, t := range byPID {
		elapsed := (t.lastSec - t.firstSec) * 1000
		if t.cpuKnown && t.samples > 1 && elapsed >= 3000 && t.lastCPU-t.firstCPU >= 0 && t.lastCPU-t.firstCPU < elapsed*0.1 {
			r.WithoutCPU++
		}
	}
	r.States, r.Requests = rankCounts(states, 5), rankCounts(requests, 5)
	return r
}

// roundDiagnosticsFiles are the per-round files written by the samplers above.
func roundDiagnosticsFiles(dir, base string) (dbWaits, dbLog, stuck, appLog string) {
	return filepath.Join(dir, base+"-banco-esperas.tsv"), filepath.Join(dir, base+"-banco-log.txt"),
		filepath.Join(dir, base+"-php-presos.tsv"), filepath.Join(dir, base+"-app.log")
}
