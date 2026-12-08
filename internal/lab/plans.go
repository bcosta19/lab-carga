package lab

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// QueryPlan is the EXPLAIN ANALYZE of one of the heaviest query patterns of a round,
// run after the round on the idle database, in a read-only transaction. A fast plan
// for a query that was slow under load points to queueing, not to the query itself.
type QueryPlan struct {
	Query string `json:"consulta"` // same text as the pattern in the round's queries
	Plan  string `json:"plano,omitempty"`
	Error string `json:"erro,omitempty"`
}

// querySample is a concrete execution of a pattern, recorded by the database during the round.
type querySample struct {
	sql    string
	params []string // SQL literals of $1..$n (PostgreSQL extended protocol)
	sec    float64
}

// maxPlans bounds the time spent after each round: each plan runs the query again.
const maxPlans = 5

var (
	reDollarParam   = regexp.MustCompile(`\$\d+`)
	rePGDuration    = regexp.MustCompile(`LOG:\s+duration: ([\d.]+) ms\s+(?:execute [^:]*|statement): (.*)$`)
	rePGParameters  = regexp.MustCompile(`DETAIL:\s+Parameters: (.*)$`)
	reLockingSelect = regexp.MustCompile(`(?i)\bfor\s+(update|share|no\s+key\s+update|key\s+share)\b|\block\s+in\s+share\s+mode\b`)
	// Reads that still act outside the table data (files, large objects, other servers,
	// locks, sequences, sleeps) are not run again.
	reSideEffects = regexp.MustCompile(`(?i)\binto\s+(outfile|dumpfile)\b|\bpg_(write|read)_|\blo_(import|export|unlink|put|from_bytea|create)\b|` +
		`\bdblink|\bpg_advisory|\bget_lock\b|\bnextval\b|\bsetval\b|\bsleep\s*\(|\bpg_sleep|\bpg_terminate_backend|\bpg_cancel_backend|\bload_file\s*\(|\bpg_notify\b`)
)

// planKey matches a pg_stat_statements pattern with its concrete executions in the log:
// pg_stat_statements keeps $n (or replaces literals by $n) where the log has the
// statement as sent. Unlike queryPattern, identifiers in double quotes are kept:
// in PostgreSQL they are table and column names, not values.
func planKey(sql string) string {
	s := reDollarParam.ReplaceAllString(sql, "?")
	s = reSingleQuoted.ReplaceAllString(s, "?")
	s = reNumber.ReplaceAllString(s, "?")
	s = reInList.ReplaceAllString(s, "(?+)")
	return strings.TrimSpace(reSpaces.ReplaceAllString(s, " "))
}

// isReadQuery accepts only plain reads, which the read-only transaction can run again;
// locking reads would fail there and reads with side effects are left out.
func isReadQuery(sql string) bool {
	s := strings.ToLower(strings.TrimLeft(sql, "( \t\r\n"))
	return (strings.HasPrefix(s, "select") || strings.HasPrefix(s, "with")) &&
		!reLockingSelect.MatchString(sql) && !reSideEffects.MatchString(sql)
}

// postgresSamples reads from the database log the statements of the measured window
// (slow ones and the sample of the others), keeping the slowest of each pattern, and
// turns the extra logging off so restoration and warmup run as before.
func (c *runRunner) postgresSamples(ctx context.Context) map[string]*querySample {
	defer c.psql(ctx, "app", "ALTER SYSTEM RESET log_min_duration_statement", "ALTER SYSTEM RESET log_min_duration_sample",
		"ALTER SYSTEM RESET log_statement_sample_rate", "SELECT pg_reload_conf()")
	if c.measureStart.IsZero() {
		return nil
	}
	since := c.measureStart.Add(-time.Second).UTC().Format(time.RFC3339)
	cmd := c.command(ctx, "docker", c.compose("logs", "--no-color", "--no-log-prefix", "--since", since, c.svc("db"))...)
	cmd.Stdout = nil
	out, err := cmd.StdoutPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		fmt.Fprintf(c.log, "aviso: não foi possível ler o log do PostgreSQL para os planos de execução: %v\n", err)
		return nil
	}
	// Streamed: a saturated round logs many slow statements; only one per pattern is kept.
	samples := parsePostgresSamples(out)
	io.Copy(io.Discard, out)
	cmd.Wait()
	if len(samples) == 0 {
		fmt.Fprintln(c.log, "aviso: o log do PostgreSQL não trouxe exemplos de consultas; sem planos de execução nesta rodada "+
			"(o banco pode ter log em arquivo, em CSV/JSON ou ajustes de log em banco_ajustes)")
	}
	return samples
}

// parsePostgresSamples reads "duration: … execute|statement: <sql>" entries, their
// continuation lines (PostgreSQL prefixes them with a tab) and the "Parameters:" detail.
func parsePostgresSamples(log io.Reader) map[string]*querySample {
	samples := map[string]*querySample{}
	var cur *querySample
	var buf []string
	inDetail := false
	finish := func() {
		if cur == nil {
			return
		}
		if inDetail {
			params, ok := parsePGParameters(strings.Join(buf, "\n"))
			if !ok {
				cur = nil
				return
			}
			cur.params = params
		} else {
			cur.sql = strings.Join(buf, "\n")
		}
	}
	commit := func() {
		finish()
		if cur != nil && (len(cur.params) > 0 || !reDollarParam.MatchString(cur.sql)) {
			key := planKey(cur.sql)
			if old := samples[key]; old == nil || cur.sec > old.sec {
				samples[key] = cur
			}
		}
		cur, buf, inDetail = nil, nil, false
	}
	s := bufio.NewScanner(log)
	s.Buffer(make([]byte, 64<<10), 4<<20)
	for s.Scan() {
		line := s.Text()
		if strings.HasPrefix(line, "\t") {
			if cur != nil {
				buf = append(buf, line[1:])
			}
			continue
		}
		if m := rePGParameters.FindStringSubmatch(line); m != nil && cur != nil && !inDetail {
			finish()
			if cur != nil {
				buf, inDetail = []string{m[1]}, true
			}
			continue
		}
		commit()
		if m := rePGDuration.FindStringSubmatch(line); m != nil {
			ms, _ := strconv.ParseFloat(m[1], 64)
			cur, buf = &querySample{sec: ms / 1000}, []string{m[2]}
		}
	}
	commit()
	return samples
}

// parsePGParameters reads "$1 = '5', $2 = NULL", keeping each value as an SQL literal.
func parsePGParameters(s string) ([]string, bool) {
	var params []string
	for i := 1; s != ""; i++ {
		prefix := fmt.Sprintf("$%d = ", i)
		if !strings.HasPrefix(s, prefix) {
			return nil, false
		}
		s = s[len(prefix):]
		var v string
		switch {
		case strings.HasPrefix(s, "NULL"):
			v, s = "NULL", s[len("NULL"):]
		case strings.HasPrefix(s, "'"):
			j := 1
			for {
				k := strings.IndexByte(s[j:], '\'')
				if k < 0 {
					return nil, false
				}
				j += k + 1
				if j < len(s) && s[j] == '\'' {
					j++ // '' is an escaped quote
					continue
				}
				break
			}
			v, s = s[:j], s[j:]
		default:
			return nil, false
		}
		params = append(params, v)
		if s != "" && !strings.HasPrefix(s, ", ") {
			return nil, false
		}
		s = strings.TrimPrefix(s, ", ")
	}
	return params, len(params) > 0
}

// mysqlUnescape undoes the escaping of the client in batch mode (-B).
func mysqlUnescape(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 == len(s) {
			b.WriteByte(s[i])
			continue
		}
		i++
		switch s[i] {
		case 'n':
			b.WriteByte('\n')
		case 't':
			b.WriteByte('\t')
		case '0':
			b.WriteByte(0)
		case '\\':
			b.WriteByte('\\')
		default:
			b.WriteByte('\\')
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// explainQueries writes the plans of the heaviest read patterns among those in the
// report, using the concrete example the database recorded for each one.
func (c *runRunner) explainQueries(ctx context.Context, list []*queryGroup, file string) {
	var plans []QueryPlan
	for _, g := range list[:min(len(list), 25)] {
		if len(plans) == maxPlans {
			break
		}
		if g.example == nil || g.Executions == 0 || isQueueQuery(g.Query) || !isReadQuery(g.example.sql) {
			continue
		}
		p := QueryPlan{Query: truncate(g.Query, 400)}
		if plan, err := c.explain(ctx, g.example); err != nil {
			p.Error = truncate(err.Error(), 500)
		} else {
			p.Plan = truncate(plan, 20000)
		}
		plans = append(plans, p)
	}
	if len(plans) == 0 {
		return
	}
	b, _ := json.MarshalIndent(plans, "", "  ")
	os.WriteFile(file, b, 0o644)
}

// explain runs EXPLAIN ANALYZE in a read-only transaction with a time limit.
func (c *runRunner) explain(ctx context.Context, s *querySample) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	var args []string
	if c.isMySQLDB() {
		client, _ := c.mysqlClient()
		sql := "SET SESSION TRANSACTION READ ONLY; SET SESSION max_execution_time = 30000; EXPLAIN ANALYZE " + s.sql
		if c.dbEngine() == "mariadb" {
			sql = "SET SESSION TRANSACTION READ ONLY; SET SESSION max_statement_time = 30; ANALYZE FORMAT=JSON " + s.sql
		}
		args = c.compose("exec", "-T", "-e", "MYSQL_PWD=root", c.svc("db"), client, "-uroot",
			"--default-character-set=utf8mb4", "-N", "-B", "app", "-e", sql)
	} else {
		args = c.compose("exec", "-T", c.svc("db"), "psql", "-U", "app", "-d", "app", "-q", "-At", "-v", "ON_ERROR_STOP=1",
			"-c", "BEGIN READ ONLY", "-c", "SET LOCAL statement_timeout = '30s'")
		if len(s.params) > 0 {
			args = append(args, "-c", "PREPARE lab_plano AS "+s.sql,
				"-c", "EXPLAIN (ANALYZE, BUFFERS) EXECUTE lab_plano("+strings.Join(s.params, ", ")+")")
		} else {
			args = append(args, "-c", "EXPLAIN (ANALYZE, BUFFERS) "+s.sql)
		}
		args = append(args, "-c", "ROLLBACK")
	}
	cmd := c.command(ctx, "docker", args...)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		if msg := strings.TrimSpace(errOut.String()); msg != "" {
			return "", errors.New(msg)
		}
		return "", err
	}
	plan := out.String()
	if c.isMySQLDB() {
		plan = mysqlUnescape(plan)
	}
	plan = strings.TrimSpace(plan)
	if plan == "" {
		return "", errors.New("o banco não devolveu o plano")
	}
	return plan, nil
}

func readPlans(file string) []QueryPlan {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	var plans []QueryPlan
	if json.Unmarshal(b, &plans) != nil {
		return nil
	}
	return plans
}
