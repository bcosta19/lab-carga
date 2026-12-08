package lab

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDemoQueueCancellationAndCompletion(t *testing.T) {
	// Neither reference preparation nor scenario validation may rely on a tool
	// installed on the recording machine.
	t.Setenv("PATH", t.TempDir())
	l := testLab(t)
	l.Demo = true
	if _, err := l.DB.DB.Exec(`INSERT INTO usuarios(id,login,nome,senha_hash,papel,ativo,criado_em,atualizado_em) VALUES
		(1,'ana','Ana Martins','hash','dev',1,'2026','2026'),
		(2,'bruno','Bruno Lima','hash','dev',1,'2026','2026')`); err != nil {
		t.Fatal(err)
	}
	if err := l.SeedDemo(1, 2); err != nil {
		t.Fatal(err)
	}
	before, err := l.LoadRun("demo-baseline")
	if err != nil {
		t.Fatal(err)
	}
	after, err := l.LoadRun("demo-current")
	if err != nil {
		t.Fatal(err)
	}
	baseline, err := l.ReadReport(before.ID)
	if err != nil {
		t.Fatal(err)
	}
	improved, err := l.ReadReport(after.ID)
	if err != nil {
		t.Fatal(err)
	}
	if before.Condition != after.Condition || baseline.Incomplete || improved.Incomplete || len(baseline.Scenarios) != 2 || len(improved.Scenarios) != 2 {
		t.Fatal("seeded reports must be complete and comparable")
	}
	for i, scenario := range improved.Scenarios {
		previous := baseline.Scenarios[i]
		if len(scenario.Levels) != 3 || scenario.Capacity != 50 || previous.Capacity >= scenario.Capacity ||
			previous.Levels[2].P95 <= scenario.Levels[2].P95 || len(scenario.Levels[2].Endpoints) == 0 {
			t.Fatalf("improvement not represented: before=%+v after=%+v", previous, scenario)
		}
	}
	baselineID, err := l.ConditionBaseline("demo-store", after.Condition)
	if err != nil || baselineID != before.ID {
		t.Fatalf("baseline: %q, %v", baselineID, err)
	}
	u, err := l.CreateRefUpload(context.Background(), "demo-store", "main", "Ana Martins")
	if err != nil {
		t.Fatal(err)
	}
	// Match the configuration endpoint's re-detection, rather than trusting only
	// in-memory detection assembled during seeding.
	u.Detection = Detect(filepath.Join(l.UploadDir(u.ID), "codigo"), filepath.Join(l.UploadDir(u.ID), "cenarios"))
	p, err := l.LoadProject("demo-store")
	if err != nil {
		t.Fatal(err)
	}
	canceled, err := l.NewRun(u, AdjustToUpload(*p.Setup, u), "Ana Martins", 1)
	if err != nil {
		t.Fatal(err)
	}
	events, unsubscribe := l.SubscribeEvents(canceled.ID)
	defer unsubscribe()
	ended := make(chan *Run, 2)
	l.OnRunFinished = func(e *Run) { ended <- e }
	ctx, cancel := context.WithCancel(context.Background())
	done := l.StartQueue(ctx)
	t.Cleanup(func() { cancel(); <-done })

	deadline := time.After(3 * time.Second)
	waiting := true
	for waiting {
		select {
		case ev := <-events:
			var state Run
			if len(ev.State) > 0 && json.Unmarshal(ev.State, &state) == nil && state.CurrentStep() != nil {
				waiting = false
			}
		case <-deadline:
			t.Fatal("simulated queue never published a running stage")
		}
	}
	if err := l.Cancel(canceled.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case e := <-ended:
		stored, err := l.LoadRun(e.ID)
		if err != nil || stored.Status != StatusCanceled || stored.FinishedAt == nil || stored.CurrentStep() != nil {
			t.Fatalf("canceled run was not finalized: %+v, %v", stored, err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("cancel did not interrupt the simulated stage")
	}

	e, err := l.NewRun(u, *p.Setup, "Bruno Lima", 2)
	if err != nil {
		t.Fatal(err)
	}
	l.Enqueue(e.ID)
	select {
	case result := <-ended:
		stored, err := l.LoadRun(result.ID)
		if err != nil || stored.ID != e.ID || stored.Status != StatusDone || stored.FinishedAt == nil {
			t.Fatalf("queue completion: %+v, %v", stored, err)
		}
		for _, step := range stored.Steps {
			if step.Status != StepOK || step.StartedAt == nil || step.FinishedAt == nil {
				t.Fatalf("unfinished simulated stage: %+v", step)
			}
		}
		if stored.Environment["demonstracao"] != demoWarning {
			t.Fatal("simulation label missing from downloadable run metadata")
		}
	case <-time.After(20 * time.Second):
		t.Fatal("simulated run exceeded accelerated duration")
	}
	report, err := l.GenerateReport(e, 2)
	if err != nil || report.Incomplete || !strings.Contains(report.Verdict.Summary, demoWarning) || len(report.Scenarios) != 2 {
		t.Fatalf("report regeneration: %+v, %v", report, err)
	}
	file, err := os.Open(filepath.Join(l.RunDir(e.ID), report.Scenarios[0].Levels[0].Base+".json.gz"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	gz, err := gzip.NewReader(file)
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	var metadata struct {
		Warning string `json:"aviso"`
	}
	if err := json.NewDecoder(gz).Decode(&metadata); err != nil || metadata.Warning != demoWarning {
		t.Fatalf("raw download is not labeled as simulated: %+v, %v", metadata, err)
	}
}
