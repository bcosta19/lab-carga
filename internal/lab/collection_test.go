package lab

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// runK6 against a fake docker: the generator container exits with the given code and
// docker inspect reports the given state. A generator killed from outside must come back
// as k6KilledError with the cause in the log and in -k6-saida.json; k6's own non-zero
// exit (99: thresholds) keeps the plain exit error.
func TestRunK6ReportsGeneratorKilledFromOutside(t *testing.T) {
	for _, tc := range []struct {
		name, state string
		code        int
		cause       string // empty: not killed from outside
	}{
		{"sem memória", `{"OOMKilled":true,"ExitCode":137,"StartedAt":"2026-11-13T18:26:16Z","FinishedAt":"2026-11-13T18:26:19.4Z"}`, 137,
			"o k6 ficou sem memória: atingiu o limite de 1,0 GB do gerador após 3,4s e foi encerrado pelo Docker (código 137)"},
		{"sinal", `{"OOMKilled":false,"ExitCode":143,"StartedAt":"2026-11-13T18:26:16Z","FinishedAt":"2026-11-13T18:26:26Z"}`, 143,
			"o k6 foi encerrado de fora pelo sinal 15 (código 143) após 10s, sem falta de memória registrada"},
		{"limites do k6", `{"OOMKilled":false,"ExitCode":99}`, 99, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			script := `#!/bin/sh
case "$1" in
run) exit "$LAB_TEST_CODE" ;;
inspect) printf '{"estado":%s,"memoria_limite":1073741824}' "$LAB_TEST_STATE" ;;
esac
`
			os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0755)
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv("LAB_TEST_CODE", fmt.Sprint(tc.code))
			t.Setenv("LAB_TEST_STATE", tc.state)
			var log bytes.Buffer
			c := &runRunner{lab: &Lab{Config: Config{K6Memory: "1g", GeneratorCPUs: "0", K6Image: "fake"}}, e: &Run{ID: "teste"},
				scenDir: dir, outDir: dir, log: &log, baseURL: "http://app"}
			err := c.runK6(context.Background(), k6Load{Flows: []string{"fila"}, VUs: []int{50}, Duration: "30s"}, "fila-50vus")

			var exit struct {
				Success bool   `json:"sucesso"`
				Cause   string `json:"causa"`
			}
			b, _ := os.ReadFile(filepath.Join(dir, "fila-50vus-k6-saida.json"))
			if json.Unmarshal(b, &exit) != nil || exit.Success || exit.Cause != tc.cause {
				t.Fatalf("k6-saida: %s", b)
			}
			var killed *k6KilledError
			if tc.cause == "" {
				var exitErr *exec.ExitError
				if errors.As(err, &killed) || !errors.As(err, &exitErr) || strings.Contains(log.String(), "erro: ") {
					t.Fatalf("saída do próprio k6 tratada como encerramento externo: %v\n%s", err, log.String())
				}
				return
			}
			if !errors.As(err, &killed) || killed.Cause != tc.cause || !strings.Contains(log.String(), "erro: "+tc.cause+"\n") {
				t.Fatalf("err=%v\nlog:\n%s", err, log.String())
			}
			if hasAdvice := strings.Contains(err.Error(), "k6_memoria"); hasAdvice != killed.OOM {
				t.Fatalf("orientação de memória fora do lugar: %v", err)
			}
		})
	}
}

func validCollection(t *testing.T, dir, base string) {
	t.Helper()
	f, err := os.Create(filepath.Join(dir, base+".json.gz"))
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	fmt.Fprintln(gz, `{"metric":"http_req_duration","type":"Point","data":{"time":"t1","value":100,"tags":{"name":"GET /painel","status":"200","expected_response":"true"}}}`)
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()
}

func TestTruncatedCollectionPreservesValidLevels(t *testing.T) {
	l := testLab(t)
	e := &Run{ID: "20260101-120000-teste", Params: Params{Scenarios: []string{"resultado"}, Levels: []int{100, 400}, Duration: "2m", Targets: defaultTargets}}
	e.Status = StatusRunning
	e.Steps = expectedSteps(e.Params)
	reportStep := len(e.Steps) - 1
	started := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	e.Steps[reportStep].Status, e.Steps[reportStep].StartedAt = StepRunning, &started
	dir := l.RunDir(e.ID)
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := l.Save(e); err != nil {
		t.Fatal(err)
	}
	validCollection(t, dir, "resultado-100vus")
	validCollection(t, dir, "resultado-400vus")
	file := filepath.Join(dir, "resultado-400vus.json.gz")
	b, _ := os.ReadFile(file)
	os.WriteFile(file, b[:len(b)-6], 0600)
	c := &runRunner{lab: l, e: e}
	collectionErr := c.generateReport()
	if collectionErr == nil {
		t.Fatal("coleta truncada deve falhar")
	}
	if err := e.Finish(StatusFailed, collectionErr.Error(), started.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if e.Steps[reportStep].Status != StepOK || e.Steps[reportStep].FinishedAt == nil {
		t.Fatalf("relatório preservado não deve ter etapa com erro: %+v", e.Steps[reportStep])
	}
	r, err := l.ReadReport(e.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Incomplete || len(r.CollectionFailures) != 1 || len(r.Scenarios) != 1 || len(r.Scenarios[0].Levels) != 1 || r.Scenarios[0].Capacity != 0 {
		t.Fatalf("relatório indevido: %+v", r)
	}
	if r.Verdict.Level != LevelCritical {
		t.Fatal("coleta incompleta não pode aprovar capacidade")
	}
	if _, err := l.ReadReport(e.ID); err != nil {
		t.Fatal("relatório parcial ausente:", err)
	}
}

func TestCollectionRejectsInterruptedGeneratorWithValidGzip(t *testing.T) {
	dir := t.TempDir()
	validCollection(t, dir, "x-400vus")
	os.WriteFile(filepath.Join(dir, "x-400vus-k6-saida.json"), []byte(`{"sucesso":false}`), 0600)
	if _, err := readLevel(dir, "x-400vus", 400, 120, steadyWindow{}, defaultTargets, nil, 0); err == nil {
		t.Fatal("gerador interrompido aceito")
	}
}

// The OOM state as recorded by docker inspect in -k6-container.json; the empty
// .json.gz left by the killed generator must not hide the cause behind "EOF".
func TestCollectionExplainsGeneratorOutOfMemory(t *testing.T) {
	killed := k6Killed([]byte(`{"estado":{"Status":"exited","OOMKilled":true,"ExitCode":137,` +
		`"StartedAt":"2026-11-13T18:26:16.886109423Z","FinishedAt":"2026-11-13T18:26:20.245044188Z"},"memoria_limite":1073741824}`))
	if killed == nil || !killed.OOM || !strings.Contains(killed.Cause, "sem memória") ||
		!strings.Contains(killed.Cause, "1,0 GB") || !strings.Contains(killed.Cause, "3,4s") {
		t.Fatalf("causa: %+v", killed)
	}
	if k6Killed([]byte(`{"estado":{"OOMKilled":false,"ExitCode":99},"memoria_limite":1073741824}`)) != nil {
		t.Fatal("limites reprovados pelo próprio k6 não são encerramento externo")
	}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "misto-50vus.json.gz"), nil, 0600)
	os.WriteFile(filepath.Join(dir, "misto-50vus-k6-saida.json"), fmt.Appendf(nil, `{"sucesso":false,"causa":%q}`, killed.Cause), 0600)
	if _, err := readLevel(dir, "misto-50vus", 50, 35, steadyWindow{}, defaultTargets, nil, 0); err == nil || err.Error() != killed.Cause {
		t.Fatalf("erro da coleta: %v", err)
	}
}

func TestThroughputIncludesFlowTeardown(t *testing.T) {
	dir := t.TempDir()
	validCollection(t, dir, "x-1vus")
	os.WriteFile(filepath.Join(dir, "x-1vus-resumo.json"), []byte(`{"requisicoes":1,"req_s":0.01}`), 0600)
	n, err := readLevel(dir, "x-1vus", 1, 30, steadyWindow{}, defaultTargets, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if n.ReqPerSec != 0.01 || n.DurationSec != 100 {
		t.Fatalf("vazão=%v duração=%v", n.ReqPerSec, n.DurationSec)
	}
}

// In the misto profile every level is a single round with all flows: the report
// reads misto-<n>vus* and has one pseudo-scenario named misto.
func TestMixedReportUsesMixedRounds(t *testing.T) {
	l := testLab(t)
	e := &Run{ID: "20260101-120000-misto", Params: Params{Scenarios: []string{"login", "busca"}, Levels: []int{10, 20},
		Duration: "1m", Targets: defaultTargets, Profile: ProfileMixed}}
	dir := l.RunDir(e.ID)
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := l.Save(e); err != nil {
		t.Fatal(err)
	}
	validCollection(t, dir, "misto-10vus")
	validCollection(t, dir, "misto-20vus")
	r, err := l.GenerateReport(e, 2)
	if err != nil {
		t.Fatal(err)
	}
	if r.Incomplete || len(r.Scenarios) != 1 || r.Scenarios[0].Name != MixedScenario || len(r.Scenarios[0].Levels) != 2 {
		t.Fatalf("relatório do misto: incompleto=%v falhas=%v cenários=%+v", r.Incomplete, r.CollectionFailures, r.Scenarios)
	}
	if r.Scenarios[0].Levels[1].Base != "misto-20vus" {
		t.Errorf("base = %q", r.Scenarios[0].Levels[1].Base)
	}
}
