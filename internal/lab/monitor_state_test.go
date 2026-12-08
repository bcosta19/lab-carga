package lab

import (
	"os"
	"testing"
	"time"
)

func TestLiveState(t *testing.T) {
	l, err := LoadLab(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	e := &Run{ID: "20260101-120000-teste", Status: StatusQueued, CreatedAt: now, Branch: "teste", Commit: "abcdef123"}
	if err := os.Mkdir(l.RunDir(e.ID), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := l.Save(e); err != nil {
		t.Fatal(err)
	}
	l.Enqueue(e.ID)
	state := l.LiveState()
	if state.Current != nil || len(state.Queue) != 1 || state.Queue[0].Position != 1 || state.Queue[0].Run.ID != e.ID || state.Queue[0].Run.Branch != e.Branch || state.Queue[0].Run.Commit != e.Commit {
		t.Fatalf("estado inesperado: %+v", state)
	}
}
