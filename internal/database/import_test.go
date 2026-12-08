package database

import (
	"os"
	"path/filepath"
	"testing"
)

func TestImportFailsWithoutMarkingComplete(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "dados", "execucoes", "x")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "execucao.json")
	if err := os.WriteFile(path, []byte(`{`), 0600); err != nil {
		t.Fatal(err)
	}
	if b, err := Open(root); err == nil {
		b.Close()
		t.Fatal("invalid import was accepted")
	}
	if err := os.WriteFile(path, []byte(`{"id":"x","envio":"e","status":"na fila","criada_em":"2024-01-01T00:00:00Z"}`), 0600); err != nil {
		t.Fatal(err)
	}
	b, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if _, err = b.LoadRun("x"); err != nil {
		t.Fatal(err)
	}
}
