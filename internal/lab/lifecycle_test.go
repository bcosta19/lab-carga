package lab

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestRunFinishTransitions(t *testing.T) {
	at := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	for _, from := range []string{StatusQueued, StatusRunning, StatusDone, StatusFailed, StatusCanceled, StatusStopped} {
		for _, to := range []string{StatusRunning, StatusDone, StatusFailed, StatusCanceled, StatusStopped, "unknown"} {
			t.Run(from+"/"+to, func(t *testing.T) {
				e := Run{Status: from, Steps: []Step{{Status: StepOK}, {Status: StepRunning}, {Status: StepPending}}}
				before := Run{Status: from, Steps: []Step{{Status: StepOK}, {Status: StepRunning}, {Status: StepPending}}}
				allowed := (from == StatusQueued && (to == StatusFailed || to == StatusCanceled || to == StatusStopped)) ||
					(from == StatusRunning && (to == StatusDone || to == StatusFailed || to == StatusCanceled || to == StatusStopped))
				err := e.Finish(to, "motivo", at)
				if !allowed {
					if err == nil || !reflect.DeepEqual(e, before) {
						t.Fatalf("invalid finish changed the run: %+v, %v", e, err)
					}
					return
				}
				if err != nil || e.Status != to || e.Error != "motivo" || e.FinishedAt == nil || !e.FinishedAt.Equal(at) {
					t.Fatalf("finish: %+v, %v", e, err)
				}
				want := StepFailed
				if to == StatusDone {
					want = StepOK
				}
				if e.Steps[0].Status != StepOK || e.Steps[1].Status != want || e.Steps[1].FinishedAt == nil ||
					!e.Steps[1].FinishedAt.Equal(at) || e.Steps[2].Status != StepPending {
					t.Fatalf("finish left inconsistent steps: %+v", e.Steps)
				}
			})
		}
	}
}

func TestQueuedEndPersistsBeforeNotification(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status string
	}{
		{"log cannot be opened", StatusFailed},
		{"canceled before starting", StatusCanceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := testLab(t)
			e := &Run{ID: "20260101-120000-teste", Status: StatusQueued, CreatedAt: time.Now()}
			if err := l.Save(e); err != nil {
				t.Fatal(err)
			}
			calls := 0
			l.OnRunFinished = func(ended *Run) {
				calls++
				persisted, err := l.LoadRun(ended.ID)
				if err != nil || persisted.Status != tc.status || persisted.FinishedAt == nil || persisted.Error == "" {
					t.Fatalf("notification preceded the persisted end: %+v, %v", persisted, err)
				}
				// The callback can read the queue without deadlocking.
				l.Running()
			}
			if tc.status == StatusFailed {
				if err := os.MkdirAll(filepath.Join(l.RunDir(e.ID), "log.txt"), 0o755); err != nil {
					t.Fatal(err)
				}
				l.process(context.Background(), context.Background(), &activeRun{id: e.ID}, nil)
			} else {
				l.Enqueue(e.ID)
				if err := l.Cancel(e.ID); err != nil {
					t.Fatal(err)
				}
				if l.QueuePosition(e.ID) != 0 {
					t.Fatal("canceled run remains in the queue")
				}
			}
			if calls != 1 {
				t.Fatalf("finished notifications: %d; want 1", calls)
			}
		})
	}
}
