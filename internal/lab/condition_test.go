package lab

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestConditionSignature(t *testing.T) {
	l := testLab(t)
	p := DefaultParams(testUpload())
	a := l.conditionSignature(p, p.DB)
	if len(a) != 64 || a != l.conditionSignature(p, p.DB) {
		t.Fatal("assinatura não determinística", a)
	}
	p.Targets.P95Ms++
	if got := l.conditionSignature(p, p.DB); got != a {
		t.Fatal("metas alteraram a condição")
	}
	p.AppCPU = "3"
	if got := l.conditionSignature(p, p.DB); got == a {
		t.Fatal("CPU do PHP não alterou a condição")
	}
	p.AppCPU = "2"
	l.Config.GeneratorCPUs += ",99"
	if got := l.conditionSignature(p, p.DB); got == a {
		t.Fatal("CPU do gerador não alterou a condição")
	}
}

func TestNewRunCondition(t *testing.T) {
	l := testLab(t)
	u := testUpload()
	u.ID = "20260101-100000-envio"
	p := DefaultParams(u)
	e, err := l.NewRun(u, p, "teste")
	if err != nil {
		t.Fatal(err)
	}
	var condition string
	if err := l.DB.DB.QueryRow("SELECT condicao FROM execucoes WHERE id=?", e.ID).Scan(&condition); err != nil {
		t.Fatal(err)
	}
	if condition == "" || condition != e.Condition {
		t.Fatalf("coluna %q, execução %q", condition, e.Condition)
	}
	loaded, err := l.LoadRun(e.ID)
	if err != nil || loaded.Condition != condition {
		t.Fatalf("carregada: %+v, %v", loaded, err)
	}
}

func TestImportBackfillsCondition(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "dados", "execucoes", "20260101-100000-antiga")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	e := Run{ID: "20260101-100000-antiga", DB: "pgsql", Params: DefaultParams(testUpload()), CreatedAt: time.Now(), Status: StatusDone}
	b, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "execucao.json"), b, 0600); err != nil {
		t.Fatal(err)
	}
	l, err := LoadLab(root)
	if err != nil {
		t.Fatal(err)
	}
	defer l.DB.Close()
	loaded, err := l.LoadRun(e.ID)
	if err != nil {
		t.Fatal(err)
	}
	var col string
	if err := l.DB.DB.QueryRow("SELECT condicao FROM execucoes WHERE id=?", e.ID).Scan(&col); err != nil {
		t.Fatal(err)
	}
	if col == "" || col != loaded.Condition {
		t.Fatalf("importação: coluna=%q JSON=%q", col, loaded.Condition)
	}
}

func TestHistoryAndBaseline(t *testing.T) {
	l := testLab(t)
	p := &Project{ID: "projeto", Name: "Nome", CreatedAt: time.Now()}
	if err := l.saveProject(p); err != nil {
		t.Fatal(err)
	}
	u := Upload{ID: "envio", Project: p.Name, Repository: p.ID, CreatedAt: time.Now()}
	b, err := json.Marshal(u)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.DB.SaveUpload(b); err != nil {
		t.Fatal(err)
	}
	if _, err := l.DB.DB.Exec(`INSERT INTO usuarios(id,login,nome,senha_hash,papel,criado_em,atualizado_em) VALUES(1,'dev','Dev','hash','dev','2026','2026')`); err != nil {
		t.Fatal(err)
	}
	for i, status := range []string{StatusDone, StatusDone, StatusQueued} {
		e := &Run{ID: []string{"20260101-100000-a", "20260101-100000-b", "20260101-100000-c"}[i], Upload: u.ID, Project: p.Name, Condition: "condicao", Status: status, CreatedAt: time.Date(2026, 1, 1, i, 0, 0, 0, time.UTC)}
		if err := l.Save(e); err != nil {
			t.Fatal(err)
		}
	}
	runs, err := l.ProjectRuns(p.ID)
	if err != nil || len(runs) != 3 || runs[0].Status != StatusQueued {
		t.Fatalf("execuções do projeto: %+v, %v", runs, err)
	}
	runs, err = l.ProjectCompletedRuns(p.ID)
	if err != nil || len(runs) != 2 || runs[0].Status != StatusDone || runs[1].Status != StatusDone {
		t.Fatalf("execuções concluídas do projeto: %+v, %v", runs, err)
	}
	conditions, err := l.ListConditions(p.ID)
	if err != nil || len(conditions) != 1 || conditions[0].Count != 3 {
		t.Fatalf("condições: %+v, %v", conditions, err)
	}
	history, err := l.ConditionHistory(p.ID, "condicao")
	if err != nil || len(history) != 2 || history[0].ID != "20260101-100000-b" {
		t.Fatalf("histórico: %+v, %v", history, err)
	}
	if err := l.SetBaseline(p.ID, "condicao", history[0].ID, 1); err != nil {
		t.Fatal(err)
	}
	ref, err := l.ConditionBaseline(p.ID, "condicao")
	if err != nil || ref != history[0].ID {
		t.Fatalf("referência: %q, %v", ref, err)
	}
	if err := l.SetBaseline(p.ID, "outra", history[0].ID, 1); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("referência inválida: %v", err)
	}
	if err := l.RemoveBaseline(p.ID, "condicao"); err != nil {
		t.Fatal(err)
	}
	ref, err = l.ConditionBaseline(p.ID, "condicao")
	if err != nil || ref != "" {
		t.Fatalf("referência removida: %q, %v", ref, err)
	}
}

func TestProjectHistoryRequiresConfirmedUpload(t *testing.T) {
	l := testLab(t)
	created := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	p := &Project{ID: "projeto", Name: "Nome atual", Upload: "envio-legado", CreatedAt: created}
	if err := l.saveProject(p); err != nil {
		t.Fatal(err)
	}
	if _, err := l.DB.DB.Exec(`INSERT INTO usuarios(id,login,nome,senha_hash,papel,criado_em,atualizado_em) VALUES(1,'admin','Admin','hash','admin','2026','2026')`); err != nil {
		t.Fatal(err)
	}
	const condition = "condicao"
	for _, tc := range []struct {
		name    string
		upload  *Upload
		project string
	}{
		{"renomeado", &Upload{ID: "envio-repo", Project: "Nome antigo", Repository: p.ID, CreatedAt: created}, p.ID},
		{"legado", &Upload{ID: p.Upload, Project: "Nome antigo", CreatedAt: created}, p.ID},
		{"avulso", &Upload{ID: "envio-avulso", Project: p.Name, CreatedAt: created.Add(time.Hour)}, ""},
		{"sem-vinculo", &Upload{ID: "envio-sem-vinculo", Project: p.Name, CreatedAt: created}, ""},
		{"outro-repo", &Upload{ID: "envio-outro-repo", Project: p.Name, Repository: "outro", CreatedAt: created}, ""},
		{"slug-reutilizado", &Upload{ID: "envio-slug-reutilizado", Project: p.Name, Repository: p.ID, CreatedAt: created.Add(-time.Hour)}, ""},
		{"sem-envio", nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := &Run{ID: "20260101-100000-" + tc.name, Upload: "inexistente", Project: p.Name, Condition: condition, Status: StatusDone, CreatedAt: created.Add(time.Hour)}
			if tc.upload != nil {
				if err := l.SaveUpload(tc.upload); err != nil {
					t.Fatal(err)
				}
				e.Upload, e.Project = tc.upload.ID, tc.upload.Project
			}
			if err := l.Save(e); err != nil {
				t.Fatal(err)
			}
			if id, err := l.RunProjectID(e.ID); err != nil || id != tc.project {
				t.Fatalf("projeto de %q: %q, %v", e.ID, id, err)
			}
			err := l.SetBaseline(p.ID, condition, e.ID, 1)
			if tc.project == "" {
				if !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("referência sem vínculo: %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
	conditions, err := l.ListConditions(p.ID)
	if err != nil || len(conditions) != 1 || conditions[0].Count != 2 {
		t.Fatalf("condições: %+v, %v", conditions, err)
	}
	history, err := l.ConditionHistory(p.ID, condition)
	if err != nil || len(history) != 2 || history[0].ID != "20260101-100000-renomeado" || history[1].ID != "20260101-100000-legado" {
		t.Fatalf("histórico: %+v, %v", history, err)
	}
	if ref, err := l.ConditionBaseline(p.ID, condition); err != nil || ref != history[1].ID {
		t.Fatalf("referência após rejeitar execuções sem vínculo: %q, %v", ref, err)
	}

	// References saved by older builds must not expose a run linked by name.
	if _, err := l.DB.DB.Exec("UPDATE referencias SET execucao=? WHERE projeto=? AND condicao=?",
		"20260101-100000-avulso", p.ID, condition); err != nil {
		t.Fatal(err)
	}
	if ref, err := l.ConditionBaseline(p.ID, condition); err != nil || ref != "" {
		t.Fatalf("referência antiga sem vínculo: %q, %v", ref, err)
	}

	other := &Project{ID: "outro", Name: "Outro projeto", Upload: p.Upload, CreatedAt: created}
	if err := l.saveProject(other); err != nil {
		t.Fatal(err)
	}
	if id, err := l.RunProjectID(history[1].ID); err != nil || id != "" {
		t.Fatalf("envio legado com vínculo ambíguo: %q, %v", id, err)
	}
	p.Upload = "envio-outro-repo"
	if err := l.saveProject(p); err != nil {
		t.Fatal(err)
	}
	if id, err := l.RunProjectID("20260101-100000-outro-repo"); err != nil || id != other.ID {
		t.Fatalf("o repositório explícito prevalece: %q, %v", id, err)
	}
}
