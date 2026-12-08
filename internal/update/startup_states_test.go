package update

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStartupRecoveryStates(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  func(*testing.T)
	}{
		{"confirmation interrupted after marker removal", func(t *testing.T) {
			root, exe, restored := rollbackFixture(t, 7)
			g, err := Begin(root, "1.2.3")
			if err != nil || g == nil || g.Doomed() != nil || g.Confirmed() {
				t.Fatalf("begin: %v %v", g, err)
			}
			// Reproduce the durable crash boundary inside Confirm, before its outcome write.
			if err := os.Remove(markerFile(root)); err != nil {
				t.Fatal(err)
			}
			next, err := Begin(root, "1.2.3")
			if err != nil || next != nil || !next.Confirmed() || next.Doomed() != nil {
				t.Fatalf("restart after marker removal: %v %v", next, err)
			}
			if err := next.Rollback(context.Background(), errors.New("must not roll back")); err != nil {
				t.Fatal(err)
			}
			if markerExists(root) {
				t.Fatal("restart recreated the marker")
			}
			if o, err := readOutcome(filepath.Dir(markerFile(root))); err != nil || o != nil {
				t.Fatalf("restart invented an outcome: %+v %v", o, err)
			}
			assertRecoveryFile(t, exe, "novo")
			assertRecoveryFile(t, exe+".anterior", "velho")
			assertRecoveryFile(t, filepath.Join(root, "dados", "lab.db"), "banco")
			if len(*restored) != 0 {
				t.Fatalf("unexpected database restore: %v", *restored)
			}
		}},
		{"missing previous binary preserves doomed restart", func(t *testing.T) {
			root, exe, restored := rollbackFixture(t, 7)
			if err := os.Remove(exe + ".anterior"); err != nil {
				t.Fatal(err)
			}
			g, err := Begin(root, "1.2.3")
			if err != nil || g == nil || g.Doomed() != nil || g.Confirmed() {
				t.Fatalf("begin: %v %v", g, err)
			}
			before, err := os.ReadFile(markerFile(root))
			if err != nil {
				t.Fatal(err)
			}
			if err := g.Rollback(context.Background(), errors.New("startup failed")); err == nil {
				t.Fatal("rollback without previous binary succeeded")
			}
			assertRecoveryFile(t, markerFile(root), string(before))
			next, err := Begin(root, "1.2.3")
			if err != nil || next == nil || next.Doomed() == nil || next.Confirmed() {
				t.Fatalf("failed rollback lost restart protection: %v %v", next, err)
			}
			assertRecoveryFile(t, markerFile(root), string(before))
			assertRecoveryFile(t, exe, "novo")
			assertRecoveryFile(t, filepath.Join(root, "dados", "lab.db"), "banco")
			if len(*restored) != 0 {
				t.Fatalf("unexpected database restore: %v", *restored)
			}
			o, err := readOutcome(filepath.Dir(markerFile(root)))
			if err != nil || o == nil || o.OK || o.Version != "1.2.3" || o.Previous != "0.1.0" || !strings.Contains(o.Error, "startup failed") || !strings.Contains(o.Error, exe+".anterior") {
				t.Fatalf("failed rollback outcome: %+v %v", o, err)
			}
		}},
	} {
		t.Run(tc.name, tc.run)
	}
}

func TestInterruptedPreservesNewerAttempt(t *testing.T) {
	for _, tc := range []struct {
		name   string
		target string
	}{
		{"same target with newer creation", "1.2.3"},
		{"different target", "1.3.0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeMarker(t, root, Marker{Target: "1.2.3", CreatedAt: "2026-11-12T10:00:00Z"})
			g, err := Begin(root, "1.2.3")
			if err != nil || g == nil || g.Doomed() != nil || g.Confirmed() {
				t.Fatalf("begin: %v %v", g, err)
			}
			writeMarker(t, root, Marker{Target: tc.target, Previous: "1.2.2", CreatedAt: "2026-11-12T11:00:00Z", Attempts: 1})
			before, err := os.ReadFile(markerFile(root))
			if err != nil {
				t.Fatal(err)
			}
			g.Interrupted()
			assertRecoveryFile(t, markerFile(root), string(before))
			if g.Confirmed() || g.Doomed() != nil {
				t.Fatal("interruption changed the old guard state")
			}
			next, err := Begin(root, tc.target)
			if err != nil || next == nil || next.Doomed() == nil || next.Confirmed() {
				t.Fatalf("newer attempt lost restart protection: %v %v", next, err)
			}
			assertRecoveryFile(t, markerFile(root), string(before))
			if o, err := readOutcome(filepath.Dir(markerFile(root))); err != nil || o != nil {
				t.Fatalf("interruption invented an outcome: %+v %v", o, err)
			}
		})
	}
}

func assertRecoveryFile(t *testing.T, file, want string) {
	t.Helper()
	got, err := os.ReadFile(file)
	if err != nil || string(got) != want {
		t.Fatalf("file %s = %q, %v; want %q", file, got, err, want)
	}
}
