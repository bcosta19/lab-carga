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
	"sort"
	"strconv"
	"strings"
	"time"
)

// sample records container CPU/memory (every ~2s, the duration of docker stats
// itself), PHP-FPM status, the database sessions caught waiting and the PHP processes
// stuck in a request (every ~5s) until ctx is done.
func (c *runRunner) sample(ctx context.Context, base string) {
	services := map[string]string{"lab-k6-" + c.e.ID: "k6"}
	out, psErr := c.outputFrom(ctx, "docker", c.compose("ps", "--format", "{{.Name}}\t{{.Service}}")...)
	if psErr != nil && ctx.Err() == nil {
		c.recordCollection("stats", "erro", "Não foi possível identificar os containers da rodada.")
	}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if name, svc, ok := strings.Cut(line, "\t"); ok {
			services[name] = c.label(svc)
		}
	}

	stats, err := os.Create(filepath.Join(c.outDir, base+"-stats.csv"))
	if err != nil {
		c.recordCollection("stats", "erro", "Não foi possível gravar as métricas dos containers.")
	} else {
		defer stats.Close()
		fmt.Fprintln(stats, "timestamp,servico,cpu_perc,mem_usage")
	}

	// Try FPM status in project images too; unsupported endpoints are reported,
	// rather than silently disabling process diagnostics for those environments.
	fpm, err := os.Create(filepath.Join(c.outDir, base+"-fpm.jsonl"))
	if err != nil {
		c.recordCollection("php_status", "erro", "Não foi possível gravar o status do PHP-FPM.")
	} else {
		defer fpm.Close()
	}
	dbWaits, _, stuck, _ := roundDiagnosticsFiles(c.outDir, base)
	var lastFPM, lastDB time.Time

	for ctx.Err() == nil {
		if time.Since(lastFPM) >= waitSampleEvery {
			lastFPM = time.Now()
			b, statusErr := exec.CommandContext(ctx, "docker", c.compose("exec", "-T", c.svc("web"), "wget", "-qO-",
				"http://127.0.0.1/fpm-status?json&full")...).Output()
			if statusErr != nil {
				if ctx.Err() == nil {
					c.recordCollection("php_status", "erro", "O endpoint detalhado do PHP-FPM não está disponível neste ambiente.")
					c.recordCollection("php_kernel", "indisponivel", "A inspeção de /proc depende dos PIDs do status detalhado do PHP-FPM.")
				}
			} else if !json.Valid(b) {
				c.recordCollection("php_status", "erro", "O endpoint do PHP-FPM não retornou JSON válido.")
			} else {
				b = stripNewlines(b)
				if fpm != nil {
					if _, err := fpm.Write(append(b, '\n')); err != nil {
						c.recordCollection("php_status", "erro", "Não foi possível gravar o status do PHP-FPM.")
					}
				}
				c.inspectStuck(ctx, b, stuck)
			}
		}
		if time.Since(lastDB) >= waitSampleEvery {
			lastDB = time.Now()
			c.sampleDBWaits(ctx, dbWaits)
		}
		out, err := exec.CommandContext(ctx, "docker", "stats", "--no-stream", "--format", "{{.Name}}\t{{.CPUPerc}}\t{{.MemUsage}}").Output()
		if err != nil {
			if ctx.Err() == nil {
				c.recordCollection("stats", "erro", "Não foi possível consultar CPU e memória dos containers.")
			}
			select {
			case <-ctx.Done():
			case <-time.After(time.Second):
			}
			continue
		}
		now := time.Now().Unix()
		if stats == nil {
			continue
		}
		recorded := false
		for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			fields := strings.Split(line, "\t")
			if len(fields) != 3 {
				continue
			}
			if svc, ok := services[fields[0]]; ok {
				_, writeErr := fmt.Fprintf(stats, "%d,%s,%s,%s\n", now, svc, strings.TrimSuffix(fields[1], "%"),
					strings.TrimSpace(strings.Split(fields[2], "/")[0]))
				if writeErr != nil {
					c.recordCollection("stats", "erro", "Não foi possível gravar as métricas dos containers.")
				}
				recorded = true
			}
		}
		if recorded {
			c.recordCollection("stats", "ok", "")
		}
	}
}

func stripNewlines(b []byte) []byte {
	return []byte(strings.ReplaceAll(strings.TrimSpace(string(b)), "\n", " "))
}

// Laravel uses prepared statements, which MySQL's performance_schema does not aggregate
// by digest; therefore queries are routed to the slow log (in a table) during the round.
// In PostgreSQL, pg_stat_statements aggregates automatically, and the server log gets
// the slow statements plus a sample of the others, with their parameters: the
// concrete examples that EXPLAIN ANALYZE needs after the round.
func (c *runRunner) enableQueryLog(ctx context.Context) {
	c.measureStart = time.Now()
	if c.isMySQLDB() {
		c.mysql(ctx, `SET GLOBAL slow_query_log = 0; TRUNCATE mysql.slow_log;
			SET GLOBAL log_output = 'TABLE'; SET GLOBAL long_query_time = 0; SET GLOBAL slow_query_log = 1;`, nil)
		return
	}
	c.psql(ctx, "app", "CREATE EXTENSION IF NOT EXISTS pg_stat_statements", "SELECT pg_stat_statements_reset()")
	// log_lock_waits: lock waits longer than deadlock_timeout (1 s) reach the log, read by collectDBLog.
	if _, err := c.psql(ctx, "app", "ALTER SYSTEM SET log_min_duration_statement = 100",
		"ALTER SYSTEM SET log_min_duration_sample = 0", "ALTER SYSTEM SET log_statement_sample_rate = 0.002",
		"ALTER SYSTEM SET log_lock_waits = on", "SELECT pg_reload_conf()"); err != nil {
		fmt.Fprintf(c.log, "aviso: sem exemplos de consultas para os planos de execução: %v\n", err)
		c.recordCollection("banco_log", "erro", "Não foi possível habilitar o registro de esperas por locks do PostgreSQL.")
	}
}

// collectQueries writes the top 25 query patterns by total execution time and returns
// them, with a concrete example of each when the database recorded one.
// The first line records the total number of queries executed in the round.
func (c *runRunner) collectQueries(ctx context.Context, file string) []*queryGroup {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	var list []*queryGroup
	total := 0
	if c.isMySQLDB() {
		c.mysql(ctx, "SET GLOBAL slow_query_log = 0;", nil)
		groups := map[string]*queryGroup{}
		err := c.mysql(ctx, `SELECT TIME_TO_SEC(query_time) + MICROSECOND(query_time) / 1e6, rows_examined,
			CONVERT(sql_text USING utf8mb4) FROM mysql.slow_log WHERE db = 'app'`, func(line string) {
			parts := strings.SplitN(line, "\t", 3)
			if len(parts) < 3 || ignoreQuery(parts[2]) {
				return
			}
			sec, _ := strconv.ParseFloat(parts[0], 64)
			rows, _ := strconv.ParseInt(parts[1], 10, 64)
			key := queryPattern(parts[2])
			g := groups[key]
			if g == nil {
				g = &queryGroup{Query: key}
				groups[key] = g
			}
			if g.example == nil || sec > g.example.sec {
				g.example = &querySample{sql: mysqlUnescape(parts[2]), sec: sec}
			}
			g.TotalSec += sec
			g.Executions++
			g.Rows += rows
			if !isQueueQuery(key) {
				total++
			}
		})
		if err != nil {
			fmt.Fprintf(c.log, "aviso: não foi possível ler o slow log: %v\n", err)
			os.WriteFile(file+".erro.txt", []byte("Diagnóstico SQL incompleto: "+err.Error()+"\n"), 0o644)
			return nil
		}
		for _, g := range groups {
			list = append(list, g)
		}
	} else {
		out, err := c.psql(ctx, "app", `SELECT round((total_exec_time / 1000)::numeric, 4), calls, rows,
			regexp_replace(query, '\s+', ' ', 'g') FROM pg_stat_statements
			WHERE dbid = (SELECT oid FROM pg_database WHERE datname = 'app') AND query !~* 'pg_stat_statements|^(begin|commit|rollback|set |show )'`)
		if err != nil {
			fmt.Fprintf(c.log, "aviso: não foi possível ler o pg_stat_statements: %v\n", err)
			return nil
		}
		for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
			p := strings.SplitN(line, "\t", 4)
			if len(p) < 4 {
				continue
			}
			g := &queryGroup{Query: p[3]}
			g.TotalSec, _ = strconv.ParseFloat(p[0], 64)
			g.Executions, _ = strconv.Atoi(p[1])
			g.Rows, _ = strconv.ParseInt(p[2], 10, 64)
			if !isQueueQuery(g.Query) {
				total += g.Executions
			}
			list = append(list, g)
		}
		samples := c.postgresSamples(ctx)
		for _, g := range list {
			g.example = samples[planKey(g.Query)]
		}
	}

	sort.Slice(list, func(i, j int) bool { return list[i].TotalSec > list[j].TotalSec })
	f, err := os.Create(file)
	if err != nil {
		return list
	}
	defer f.Close()
	fmt.Fprintf(f, "# total=%d\n", total)
	fmt.Fprintln(f, "total_s\texecucoes\tmedia_ms\tlinhas_por_exec\tconsulta")
	for _, g := range list[:min(len(list), 25)] {
		if g.Executions == 0 {
			continue
		}
		fmt.Fprintf(f, "%.4f\t%d\t%.3f\t%d\t%s\n", g.TotalSec, g.Executions, g.TotalSec/float64(g.Executions)*1000,
			g.Rows/int64(g.Executions), truncate(g.Query, 400))
	}
	return list
}

// isQueueQuery reports whether sql is worker polling on the jobs table, which does not count as a request query.
func isQueueQuery(sql string) bool {
	s := strings.ToLower(sql)
	return strings.Contains(s, "from `jobs`") || strings.Contains(s, `from "jobs"`) ||
		strings.Contains(s, "update `jobs`") || strings.Contains(s, `update "jobs"`)
}

// collectQueues writes pending jobs per queue and failed jobs at the end of the round.
// Without database queues (e.g. Redis, sync), the tables do not exist and nothing is written.
func (c *runRunner) collectQueues(ctx context.Context, file string) {
	var pending, failed string
	var err error
	if c.isMySQLDB() {
		var lines []string
		err = c.mysql(ctx, "SELECT queue, COUNT(*) FROM app.jobs GROUP BY queue", func(l string) { lines = append(lines, l) })
		pending = strings.Join(lines, "\n")
		c.mysql(ctx, "SELECT COUNT(*) FROM app.failed_jobs", func(l string) { failed = l })
	} else {
		pending, err = c.psql(ctx, "app", "SELECT queue, COUNT(*) FROM jobs GROUP BY queue")
		failed, _ = c.psql(ctx, "app", "SELECT COUNT(*) FROM failed_jobs")
	}
	if err != nil {
		return
	}
	content := fmt.Sprintf("# falhos=%s\nfila\tpendentes\n%s\n", strings.TrimSpace(failed), strings.TrimSpace(pending))
	os.WriteFile(file, []byte(content), 0o644)
}

// mysql runs SQL as root on the database; each output line is passed to perLine.
func (c *runRunner) mysql(ctx context.Context, sql string, perLine func(string)) error {
	client, _ := c.mysqlClient()
	cmd := c.command(ctx, "docker", c.compose("exec", "-T", "-e", "MYSQL_PWD=root", c.svc("db"),
		client, "-uroot", "--default-character-set=utf8mb4", "-N", "-B", "-e", sql)...)
	cmd.Stdout = nil
	outPipe, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	s := bufio.NewScanner(outPipe)
	s.Buffer(make([]byte, 1<<20), 16<<20)
	for s.Scan() {
		if perLine != nil {
			perLine(s.Text())
		}
	}
	if err := s.Err(); err != nil {
		// Without closing the pipe, a large line blocks the client and cmd.Wait forever.
		outPipe.Close()
		cmd.Process.Kill()
		cmd.Wait()
		return fmt.Errorf("leitura da saída MySQL: %w", err)
	}
	return cmd.Wait()
}

type queryGroup struct {
	Query      string  `json:"consulta"`
	TotalSec   float64 `json:"total_s"`
	Executions int     `json:"execucoes"`
	Rows       int64   `json:"linhas"`
	// Concrete execution for EXPLAIN ANALYZE (only during collection, not in the report).
	example *querySample
}

var ignoredPrefixes = []string{"prepare", "close stmt", "quit", "reset stmt", "set ", "use ", "start transaction", "commit", "rollback"}

func ignoreQuery(sql string) bool {
	s := strings.ToLower(sql)
	for _, p := range ignoredPrefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

var (
	reSingleQuoted = regexp.MustCompile(`'(?:[^'\\]|\\.)*(?:'|$)`)
	reDoubleQuoted = regexp.MustCompile(`"(?:[^"\\]|\\.)*(?:"|$)`)
	reNumber       = regexp.MustCompile(`\b(?:0x[0-9a-fA-F]+|\d+(?:\.\d+)?(?:[eE][+-]?\d+)?)\b`)
	reInList       = regexp.MustCompile(`\(\s*\?(\s*,\s*\?)+\s*\)`)
	reValuesList   = regexp.MustCompile(`(\(\?(,\s*\?)*\)\s*,\s*)+\(\?(,\s*\?)*\)`)
	reSpaces       = regexp.MustCompile(`\s+`)
	reDollarQuote  = regexp.MustCompile(`\$(?:[A-Za-z_][A-Za-z0-9_]*)?\$`)
)

// queryPattern replaces literals with ? to group executions of the same query.
func queryPattern(sql string) string {
	if reDollarQuote.MatchString(sql) {
		var normalized strings.Builder
		for {
			at := reDollarQuote.FindStringIndex(sql)
			if at == nil {
				normalized.WriteString(sql)
				break
			}
			normalized.WriteString(sql[:at[0]])
			normalized.WriteByte('?')
			tag := sql[at[0]:at[1]]
			sql = sql[at[1]:]
			end := strings.Index(sql, tag)
			if end < 0 {
				break // An incomplete literal must not expose its captured prefix.
			}
			sql = sql[end+len(tag):]
		}
		sql = normalized.String()
	}
	s := strings.NewReplacer(`\n`, " ", `\t`, " ").Replace(sql)
	s = reSingleQuoted.ReplaceAllString(s, "?")
	s = reDoubleQuoted.ReplaceAllString(s, "?")
	s = reNumber.ReplaceAllString(s, "?")
	s = reInList.ReplaceAllString(s, "(?+)")
	s = reValuesList.ReplaceAllString(s, "(...)")
	return strings.TrimSpace(reSpaces.ReplaceAllString(s, " "))
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
