package migration

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestCompletePendingResumesCleanup(t *testing.T) {
	data := exportedState(t)
	for _, removePending := range []bool{false, true} {
		name := "outcome persisted"
		if removePending {
			name = "pending removed"
		}
		t.Run(name, func(t *testing.T) {
			root := targetLab(t)
			if _, err := Stage(context.Background(), root, bytes.NewReader(data)); err != nil {
				t.Fatal(err)
			}
			if err := Confirm(root); err != nil {
				t.Fatal(err)
			}
			o, err := ApplyPending(context.Background(), root)
			if err != nil || o == nil || !o.OK {
				t.Fatalf("apply: %+v %v", o, err)
			}
			var j journal
			if ok, err := readJSON(journalFile(root), &j); err != nil || !ok {
				t.Fatalf("read journal: %v", err)
			}
			j.SafeTree = false
			j.Import.AllowLocalRepos = false
			if err := writeJSON(journalFile(root), &j); err != nil {
				t.Fatal(err)
			}
			writeFiles(t, root, map[string]string{"projetos/loja/repo/config": "[core]\n\tbare = true\n"})
			artifact := filepath.Join(root, "dados", "artefatos", "notas.md")
			if err := os.Chmod(artifact, 0o777); err != nil {
				t.Fatal(err)
			}
			if err := writeJSON(outcomeFile(root), o); err != nil {
				t.Fatal(err)
			}
			if removePending {
				if err := os.Remove(pendingFile(root)); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := Stage(context.Background(), root, bytes.NewReader(data)); !errors.Is(err, ErrBusy) {
				t.Fatalf("journal allowed replacement: %v", err)
			}
			// Recovery must use the completed journal even without pronto.json.
			resumed, err := ApplyPending(context.Background(), root)
			if err != nil || resumed == nil || !resumed.OK {
				t.Fatalf("resume completed swap: %+v %v", resumed, err)
			}
			if info, err := os.Stat(artifact); err != nil || info.Mode().Perm() != 0o755 {
				t.Fatalf("legacy artifact permissions not sanitized: %v %v", info, err)
			}
			checkApplied(t, root, resumed, true)
			if err := CompletePending(root); err != nil {
				t.Fatalf("repeated completion: %v", err)
			}
		})
	}
}

func TestRollbackResumesPersistedProgress(t *testing.T) {
	data := exportedState(t)
	for _, tc := range []struct {
		name       string
		forward    int
		reverse    int
		unrecorded bool
	}{
		{name: "direction persisted before first move"},
		{name: "partial swap", forward: 4},
		{name: "partial reverse persisted", forward: 4, reverse: 2},
		{name: "forward rename before rollback", forward: 4, unrecorded: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := targetLab(t)
			p, err := Stage(context.Background(), root, bytes.NewReader(data))
			if err != nil {
				t.Fatal(err)
			}
			if err := Confirm(root); err != nil {
				t.Fatal(err)
			}
			p.Confirmed = true
			j, err := prepare(context.Background(), root, p)
			if err != nil {
				t.Fatal(err)
			}
			for j.Completed < tc.forward {
				if err := performMove(root, j.Moves[j.Completed]); err != nil {
					t.Fatal(err)
				}
				j.Completed++
			}
			if tc.unrecorded {
				if err := performMove(root, j.Moves[j.Completed]); err != nil {
					t.Fatal(err)
				}
			}
			j.Rollback, j.Error = true, "falha de inicialização"
			if err := writeJSON(journalFile(root), j); err != nil {
				t.Fatal(err)
			}
			for range tc.reverse {
				m := j.Moves[j.Completed-1]
				if err := performMove(root, move{m.To, m.From}); err != nil {
					t.Fatal(err)
				}
				j.Completed--
				if err := writeJSON(journalFile(root), j); err != nil {
					t.Fatal(err)
				}
			}
			if err := CancelPending(root); !errors.Is(err, ErrBusy) {
				t.Fatalf("journal allowed cancellation: %v", err)
			}
			o, err := ApplyPending(context.Background(), root)
			if err != nil || o == nil || o.OK || o.Error != j.Error {
				t.Fatalf("resume rollback: %+v %v", o, err)
			}
			assertOriginalState(t, root)
			last, err := LastOutcome(root)
			if err != nil || last == nil || last.OK || last.Error != j.Error {
				t.Fatalf("failed outcome: %+v %v", last, err)
			}
			staged := openLabFile(t, filepath.Join(importDir(root), p.Dir, "lab.db"))
			defer staged.Close()
			var users int
			if err := staged.QueryRow("SELECT count(*) FROM usuarios WHERE login IN ('ana','bia')").Scan(&users); err != nil || users != 2 {
				t.Fatalf("staged users after rollback: %d %v", users, err)
			}
			if entries, err := os.ReadDir(filepath.Join(importDir(root), p.Dir, partProjects, "loja")); err != nil || len(entries) != 0 {
				t.Fatalf("staged project directory after rollback: %v %v", entries, err)
			}
			if next, err := ApplyPending(context.Background(), root); err != nil || next != nil {
				t.Fatalf("unconfirmed retry applied: %+v %v", next, err)
			}
		})
	}
}

func TestStageCleansCanceledImportOrphan(t *testing.T) {
	data := exportedState(t)
	root := targetLab(t)
	p, err := Stage(context.Background(), root, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	// CancelPending crashed after removing its marker but before removing files.
	if err := os.Remove(pendingFile(root)); err != nil {
		t.Fatal(err)
	}
	next, err := Stage(context.Background(), root, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if exists(filepath.Join(importDir(root), p.Dir)) {
		t.Fatal("canceled staging directory survived next upload")
	}
	if err := Confirm(root); err != nil {
		t.Fatal(err)
	}
	o, err := ApplyPending(context.Background(), root)
	if err != nil || o == nil || !o.OK || o.Import.Dir != next.Dir {
		t.Fatalf("replacement apply: %+v %v", o, err)
	}
	checkApplied(t, root, o, true)
}
