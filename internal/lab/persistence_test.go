package lab

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPersistenceRunsAndQueue(t *testing.T) {
	l := testLab(t)
	oldRun := &Run{ID: "20260101-100000-antiga", Status: StatusQueued, CreatedAt: time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)}
	newRun := &Run{ID: "20260101-110000-nova", Status: StatusRunning, CreatedAt: time.Date(2026, 1, 1, 11, 0, 0, 0, time.UTC)}
	started := newRun.CreatedAt
	newRun.StartedAt = &started
	newRun.Steps = []Step{
		{Name: "Concluída", Status: StepOK, StartedAt: &started, FinishedAt: &started},
		{Name: "Em andamento", Status: StepRunning, StartedAt: &started},
		{Name: "Pendente", Status: StepPending},
	}
	for _, e := range []*Run{oldRun, newRun} {
		if err := l.Save(e); err != nil {
			t.Fatal(err)
		}
	}
	list := l.ListRuns()
	if len(list) != 2 || list[0].ID != newRun.ID || list[1].ID != oldRun.ID {
		t.Fatalf("ordem: %+v", list)
	}
	filtered, err := l.DB.ListRuns(StatusQueued)
	if err != nil || len(filtered) != 1 {
		t.Fatalf("filtro: %d %v", len(filtered), err)
	}
	release := l.StartDrain()
	ctx, cancel := context.WithCancel(context.Background())
	done := l.StartQueue(ctx)
	stopped, err := l.LoadRun(newRun.ID)
	if err != nil || stopped.Status != StatusStopped {
		t.Fatalf("retomada: %+v %v", stopped, err)
	}
	if stopped.FinishedAt == nil || stopped.Duration() != stopped.FinishedAt.Sub(started).Round(time.Second) {
		t.Fatalf("duração da execução interrompida não foi encerrada: %+v", stopped)
	}
	if stopped.Steps[0].Status != StepOK || stopped.Steps[1].Status != StepFailed ||
		stopped.Steps[1].FinishedAt == nil || !stopped.Steps[1].FinishedAt.Equal(*stopped.FinishedAt) ||
		stopped.Steps[2].Status != StepPending {
		t.Fatalf("etapas após retomada: %+v", stopped.Steps)
	}
	if l.QueuePosition(oldRun.ID) != 1 {
		t.Fatal("execução pendente não retomada")
	}
	cancel()
	<-done
	release()
	if _, err = os.Stat(filepath.Join(l.RunDir(oldRun.ID), "execucao.json")); !os.IsNotExist(err) {
		t.Fatalf("JSON não deve ser gravado: %v", err)
	}
}

func TestPersistenceBranchAndCommit(t *testing.T) {
	l := testLab(t)
	e := &Run{ID: "20260101-100000-branch", Branch: "feature/login", Commit: "1234567890", Status: StatusQueued, CreatedAt: time.Now()}
	if err := l.Save(e); err != nil {
		t.Fatal(err)
	}
	var branch, commit string
	if err := l.DB.DB.QueryRow("SELECT branch, commit_sha FROM execucoes WHERE id = ?", e.ID).Scan(&branch, &commit); err != nil {
		t.Fatal(err)
	}
	if branch != e.Branch || commit != e.Commit {
		t.Fatalf("colunas: branch %q, commit %q", branch, commit)
	}
	loaded, err := l.LoadRun(e.ID)
	if err != nil || loaded.Branch != e.Branch || loaded.Commit != e.Commit {
		t.Fatalf("execução carregada: %+v, erro: %v", loaded, err)
	}
}

func TestRefCountedDrain(t *testing.T) {
	l := testLab(t)
	release1 := l.StartDrain()
	release2 := l.StartDrain()
	if draining, _ := l.DrainState(); !draining {
		t.Fatal("drenagem ausente")
	}
	release1()
	release1()
	if draining, _ := l.DrainState(); !draining {
		t.Fatal("liberação encerrou outra drenagem")
	}
	release2()
	if draining, _ := l.DrainState(); draining {
		t.Fatal("drenagem não liberada")
	}
}

func TestFreezeForUpdateKeepsQueuedRuns(t *testing.T) {
	l := testLab(t)
	queued := &Run{ID: "20260101-100000-fila", Status: StatusQueued, CreatedAt: time.Now()}
	if err := l.Save(queued); err != nil {
		t.Fatal(err)
	}
	l.Enqueue(queued.ID)
	if _, err := l.FreezeForUpdate(false); err == nil {
		t.Fatal("update now must refuse a queued run")
	}
	if _, err := l.FreezeForState(); err == nil {
		t.Fatal("state migration must refuse a queued run")
	}
	release, err := l.FreezeForUpdate(true)
	if err != nil {
		t.Fatalf("queued runs wait through the restart: %v", err)
	}
	if _, err := l.FreezeForUpdate(true); err == nil {
		t.Fatal("second freeze accepted")
	}
	if _, err := l.NewRun(&Upload{ID: "x"}, Params{}, "ana"); err == nil || !strings.Contains(err.Error(), "atualização do laboratório em andamento") {
		t.Fatalf("new runs during the update: %v", err)
	}
	if draining, _ := l.DrainState(); !draining {
		t.Fatal("freeze must hold the queue")
	}
	release()
	if draining, _ := l.DrainState(); draining {
		t.Fatal("freeze not released")
	}
	if running, queuedRuns := l.Running(); running || queuedRuns != 1 {
		t.Fatalf("running %v, queued %d", running, queuedRuns)
	}
	// A run executing refuses even with allowQueued.
	l.mu.Lock()
	l.current = &activeRun{id: "x", cancel: func() {}}
	l.mu.Unlock()
	if _, err := l.FreezeForUpdate(true); err == nil {
		t.Fatal("freeze during a running test accepted")
	}
}
