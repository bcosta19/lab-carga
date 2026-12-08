package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDemoRejectsNonLoopbackBeforeOpeningLab(t *testing.T) {
	root := filepath.Join(t.TempDir(), "real-lab")
	t.Setenv("LAB_RAIZ", root)
	for _, args := range [][]string{
		{"--demo", "--endereco", ":8090"},
		{"painel", "--demo", "--endereco", "0.0.0.0:8090"},
		{"painel", "--demo", "--endereco", "192.0.2.1:8090"},
	} {
		err := execute(context.Background(), args)
		if err == nil || !strings.Contains(err.Error(), "loopback") {
			t.Fatalf("%v: %v", args, err)
		}
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("demo touched LAB_RAIZ: %v", err)
	}
}
