package lab

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type collectionLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *collectionLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *collectionLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func collectionDocker(t *testing.T, script string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return dir
}

func TestMeasuredLogsSurviveGeneratorFailure(t *testing.T) {
	for _, mode := range []string{"killed", "missing-results", "thresholds", "cancelled"} {
		t.Run(mode, func(t *testing.T) {
			dir := collectionDocker(t, `case "$1" in
run)
 if [ "$TEST_MODE" = cancelled ]; then exec sleep 2; fi
 if [ "$TEST_MODE" = thresholds ]; then touch "$TEST_RESULTS"; exit 99; fi
 if [ "$TEST_MODE" = killed ]; then exit 137; fi
 exit 1 ;;
inspect)
 if [ "$TEST_MODE" = killed ]; then
  printf '{"estado":{"OOMKilled":true,"ExitCode":137},"memoria_limite":1073741824}'
 else
  printf '{"estado":{"OOMKilled":false,"ExitCode":1},"memoria_limite":1073741824}'
 fi ;;
logs)
 case "$*" in
 *--no-log-prefix*) printf 'process still waiting for ShareLock\n' ;;
 *) printf 'app-1 | PHP Fatal error: Allowed memory size of 268435456 bytes exhausted in /var/www/html/app/Loop.php on line 42\n' ;;
 esac ;;
esac
`)
			t.Setenv("TEST_MODE", mode)
			base := "fila-20vus"
			t.Setenv("TEST_RESULTS", filepath.Join(dir, base+".json.gz"))
			var log collectionLog
			c := &runRunner{lab: &Lab{Config: Config{K6Memory: "1g", GeneratorCPUs: "0", K6Image: "fake"}},
				e: &Run{ID: "teste"}, p: Params{DB: "pgsql", Duration: "1s"}, outDir: dir, scenDir: dir, log: &log}
			ctx := context.Background()
			if mode == "cancelled" {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, 300*time.Millisecond)
				defer cancel()
			}
			err := c.runRound(ctx, "fila", 20)
			if mode == "thresholds" && err != nil {
				t.Fatalf("threshold do próprio k6 rejeitado: %v", err)
			}
			if mode != "thresholds" && err == nil {
				t.Fatal("gerador interrompido foi aceito")
			}
			if mode == "killed" {
				var killed *k6KilledError
				if !errors.As(err, &killed) || !killed.OOM {
					t.Fatalf("causa OOM perdida: %v", err)
				}
			}
			if mode == "cancelled" && !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("cancelamento perdido: %v", err)
			}
			php := readPHPLog(filepath.Join(dir, base+"-app.log"))
			if php == nil || len(php.Fatal) != 1 || !strings.Contains(log.String(), "PHP na rodada: Fatal error") {
				t.Fatalf("evidência PHP não preservada: %+v\n%s", php, log.String())
			}
			coverage := readCollection(filepath.Join(dir, base+"-coleta.json"))
			if coverage["app_log"].Status != "ok" || coverage["banco_log"].Status != "ok" {
				t.Fatalf("coleta final ausente: %+v", coverage)
			}
			b, _ := os.ReadFile(filepath.Join(dir, base+"-banco-log.txt"))
			if !strings.Contains(string(b), "ShareLock") {
				t.Fatal("log do banco perdido")
			}
		})
	}
}

func TestWatchdogJSONLargerThanLogLineLimitIsPreserved(t *testing.T) {
	frames := make([]string, 100)
	for i := range frames {
		frames[i] = "/var/www/html/app/" + strings.Repeat("LongNamespace", 12) + "/Loop.php:42 recursive()"
	}
	payload, err := json.Marshal(map[string]any{"pid": 12, "segundos": 30, "metodo": "POST", "caminho": "/login", "pilha": frames})
	if err != nil {
		t.Fatal(err)
	}
	line := "app-1 | " + slowRequestMarker + string(payload)
	if len(line) <= appLogLineMax {
		t.Fatal("fixture não reproduz linha longa")
	}
	out, err := filterAppLog(strings.NewReader(line + "\n" + strings.Repeat("x", appLogLineMax+1) + "\n"))
	if err != nil || !strings.Contains(out, string(payload)) || !strings.Contains(out, "linha cortada") {
		t.Fatalf("filtro perdeu JSON ou deixou de limitar payload comum: %v", err)
	}
	php := parsePHPLog(strings.NewReader(out))
	if php == nil || len(php.Slow) != 1 || php.Slow[0].Cycle != 1 {
		t.Fatalf("pilha não chegou ao diagnóstico: %+v", php)
	}
}

func TestDatabaseWaitCollectionNormalizesBeforePersistence(t *testing.T) {
	for _, engine := range []string{"pgsql", "mysql", "mariadb"} {
		t.Run(engine, func(t *testing.T) {
			dir := collectionDocker(t, `printf '%s\n' "$TEST_WAITS"
exit "${TEST_EXIT:-0}"
`)
			query := "SELECT * FROM users WHERE email = 'private@example.org' AND id = 123 AND note = $body$secret text$body$ AND token = '" + strings.Repeat("sensitive", 100)
			state := "active\tLock"
			if engine != "pgsql" {
				state = "Query\tWaiting for table metadata lock"
			}
			t.Setenv("TEST_WAITS", "12:00:00\t7\t"+state+"\t\t8\t0\t0\t"+query)
			c := &runRunner{p: Params{DB: engine}, outDir: dir, log: io.Discard}
			c.startCollection("round")
			waits, dbLog, _, _ := roundDiagnosticsFiles(dir, "round")
			c.sampleDBWaits(context.Background(), waits)
			b, err := os.ReadFile(waits)
			if err != nil {
				t.Fatal(err)
			}
			for _, secret := range []string{"private@", "123", "secret text", "sensitive"} {
				if strings.Contains(string(b), secret) {
					t.Fatalf("literal %q persistido: %s", secret, b)
				}
			}
			r := readDBWaits(waits, dbLog)
			if r == nil || r.Lock != 1 || r.Long != 0 || c.collection["banco_esperas"].Status != "ok" {
				t.Fatalf("classificação de lock/coleta: %+v %+v", r, c.collection)
			}
			t.Setenv("TEST_EXIT", "1")
			c.sampleDBWaits(context.Background(), waits)
			t.Setenv("TEST_EXIT", "0")
			c.sampleDBWaits(context.Background(), waits)
			if c.collection["banco_esperas"].Status != "erro" {
				t.Fatal("amostra posterior escondeu falha de coleta")
			}
		})
	}
}

func TestEmptyDatabaseWaitsAreAvailableButFailedCollectorIsNot(t *testing.T) {
	dir := collectionDocker(t, `exit "${TEST_EXIT:-0}"`)
	c := &runRunner{p: Params{DB: "mysql"}, outDir: dir, log: io.Discard}
	c.startCollection("round")
	waits, dbLog, _, _ := roundDiagnosticsFiles(dir, "round")
	c.sampleDBWaits(context.Background(), waits)
	if c.collection["banco_esperas"].Status != "ok" || readDBWaits(waits, dbLog) != nil {
		t.Fatal("zero esperas confundido com coleta ausente")
	}
	c.collectDBLog(context.Background(), dbLog)
	if c.collection["banco_log"].Status != "indisponivel" {
		t.Fatal("log PostgreSQL declarado disponível em MySQL")
	}
	t.Setenv("TEST_EXIT", "1")
	c.saveRoundLog(context.Background(), "round")
	if c.collection["app_log"].Status != "erro" {
		t.Fatal("falha do docker logs escondida")
	}
	c.p.DB = "pgsql"
	c.measureStart = time.Now()
	c.collectDBLog(context.Background(), dbLog)
	if c.collection["banco_log"].Status != "erro" {
		t.Fatal("falha do log PostgreSQL escondida")
	}
	if readCollection(filepath.Join(dir, "historico-coleta.json")) != nil {
		t.Fatal("histórico sem cobertura ganhou coleta certificada")
	}
}

func TestKernelUnavailabilityDoesNotImplyCPUOrIdle(t *testing.T) {
	dir := collectionDocker(t, `printf '12\tS\t\t\tindisponivel\n'`)
	c := &runRunner{p: Params{DB: "mysql"}, outDir: dir, log: io.Discard}
	c.startCollection("round")
	_, _, stuck, _ := roundDiagnosticsFiles(dir, "round")
	for _, duration := range []int{11000000, 16000000} {
		status, _ := json.Marshal(map[string]any{"processes": []map[string]any{{"pid": 12, "state": "Running", "request duration": duration, "request method": "POST", "request uri": "/login"}}})
		c.inspectStuck(context.Background(), status, stuck)
	}
	r := readStuck(stuck)
	if r == nil || r.Processes != 1 || r.WithoutCPU != 0 || r.States[0].Name != "estado do kernel indisponível" {
		t.Fatalf("ausência de /proc virou inferência de CPU: %+v", r)
	}
	if c.collection["php_kernel"].Status != "erro" {
		t.Fatal("restrição do kernel não foi exposta")
	}
}

func TestProjectImageSamplesKernelEvenWithoutStatsFile(t *testing.T) {
	dir := collectionDocker(t, `case "$1" in
ps) printf 'app-container\tphp-service\n' ;;
exec)
 case "$*" in
 *wget*) printf '{"processes":[{"pid":12,"state":"Running","request duration":15000000,"request method":"POST","request uri":"/login"}]}' ;;
 *CLK_TCK*) printf '12\tS\twait_woken\t0\t100\n' ;;
 esac ;;
stats) sleep 0.05; printf 'app-container\t12%%\t20MiB / 1GiB\n' ;;
esac
`)
	if err := os.Mkdir(filepath.Join(dir, "round-stats.csv"), 0o755); err != nil {
		t.Fatal(err)
	}
	c := &runRunner{e: &Run{ID: "test"}, p: Params{DB: "mysql", Environment: EnvCompose}, outDir: dir, log: io.Discard,
		roles: map[string]string{"app": "php-service", "web": "http-service"}}
	c.startCollection("round")
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	c.sample(ctx, "round")
	if c.collection["stats"].Status != "erro" || c.collection["banco_esperas"].Status != "ok" || c.collection["php_status"].Status != "ok" || c.collection["php_kernel"].Status != "ok" {
		t.Fatalf("uma falha desligou outras coletas: %+v", c.collection)
	}
	_, _, stuck, _ := roundDiagnosticsFiles(dir, "round")
	if r := readStuck(stuck); r == nil || r.States[0].Name != "esperando rede ou arquivo (read)" {
		t.Fatalf("kernel de imagem do projeto não foi coletado: %+v", r)
	}
}

func TestDiagnosticVariablesCannotDisableAlwaysOnCollection(t *testing.T) {
	c := &runRunner{codeDir: t.TempDir(), p: Params{DB: "mysql", Variables: map[string]string{
		"LAB_CARGA": "nao", "LAB_CARGA_VIGIA": "0", "FPM_SLOWLOG": "0", "CUSTOM": "preservado",
	}}}
	vars, _, _ := c.appVars()
	if vars["LAB_CARGA"] != "sim" || vars["LAB_CARGA_VIGIA"] != "10" || vars["FPM_SLOWLOG"] != "10s" || vars["CUSTOM"] != "preservado" {
		t.Fatalf("diagnóstico foi desligado por variável extra: %+v", vars)
	}
}

func TestFatalQuotedValuesAreNotPublished(t *testing.T) {
	r := parsePHPLog(strings.NewReader("PHP Fatal error: SQLSTATE[23000] duplicate entry 'private@example.org' for key \"secret-key\" in /var/www/html/app/User.php on line 42\n"))
	if r == nil || len(r.Fatal) != 1 || strings.Contains(r.Fatal[0].Name, "private@") || strings.Contains(r.Fatal[0].Name, "secret-key") || !strings.Contains(r.Fatal[0].Name, "app/User.php on line 42") {
		t.Fatalf("fatal perdeu contexto ou expôs valores: %+v", r)
	}
}

func TestUnavailableFPMAndStatsAreExposedWithoutDisablingDatabase(t *testing.T) {
	dir := collectionDocker(t, `case "$1" in
exec)
 case "$*" in *wget*) exit 1 ;; esac ;;
stats) exit 1 ;;
esac
`)
	c := &runRunner{e: &Run{ID: "test"}, p: Params{DB: "mysql", Environment: EnvDockerfile}, outDir: dir, log: io.Discard}
	c.startCollection("round")
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	c.sample(ctx, "round")
	if c.collection["php_status"].Status != "erro" || c.collection["php_kernel"].Status != "indisponivel" ||
		c.collection["stats"].Status != "erro" || c.collection["banco_esperas"].Status != "ok" {
		t.Fatalf("falhas de coleta não expostas: %+v", c.collection)
	}
}

func TestMySQLBatchEscapesCannotExposeWaitLiterals(t *testing.T) {
	dir := collectionDocker(t, `printf '%s\n' "$TEST_WAITS"`)
	t.Setenv("TEST_WAITS", strings.Join([]string{"12:00:00", "7", "Query", "Waiting for table metadata lock", "", "8", "0", "0",
		`SELECT 'private\\'sensitive@example.org', 0xDEADBEEF, 123.4e-12`}, "\t"))
	c := &runRunner{p: Params{DB: "mysql"}, outDir: dir, log: io.Discard}
	c.startCollection("round")
	file := filepath.Join(dir, "round-banco-esperas.tsv")
	c.sampleDBWaits(context.Background(), file)
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"private", "sensitive", "DEADBEEF", "123.4"} {
		if strings.Contains(string(b), secret) {
			t.Fatalf("literal escapado persistido: %s", b)
		}
	}
}
