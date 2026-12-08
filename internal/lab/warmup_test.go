package lab

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestValidateWarmupProtocol(t *testing.T) {
	u := &Upload{DB: "mysql", Detection: Detection{Scenarios: []string{"fila", "aquecimento-gestao"}, SuggestedPHP: "8.5", DockerPort: 80}}
	for _, mode := range []string{"", "frio", "quente", "invalido"} {
		p := DefaultParams(u)
		p.Warmup = mode
		p.WarmupScenario = "aquecimento-gestao"
		err := validate(u, &p)
		if (mode == "invalido") != (err != nil) {
			t.Fatalf("modo %s: %v", mode, err)
		}
	}
	p := DefaultParams(u)
	p.WarmupScenario = "ausente"
	if validate(u, &p) == nil {
		t.Fatal("aceitou cenário desconhecido")
	}
}

func TestWarmupLevelRequiresSummaryAndChecks(t *testing.T) {
	for _, ok := range []bool{false, true} {
		t.Run(map[bool]string{false: "falha", true: "valido"}[ok], func(t *testing.T) {
			dir := t.TempDir()
			summary := filepath.Join(dir, "fila-20vus-aquecimento-resumo.json")
			script := `#!/bin/sh
if [ "$1" = "run" ]; then
 printf '%s' "$LAB_TEST_JSON" > "$LAB_TEST_RESUMO"
fi
`
			os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0755)
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv("LAB_TEST_RESUMO", summary)
			js := `{"requisicoes":4,"erros_pct":0,"checks_pct":99}`
			if ok {
				js = `{"requisicoes":4,"erros_pct":0,"checks_pct":100}`
			}
			t.Setenv("LAB_TEST_JSON", js)
			c := &runRunner{lab: &Lab{Config: Config{K6Memory: "1g", GeneratorCPUs: "0", K6Image: "fake"}}, e: &Run{ID: "teste"}, p: Params{Warmup: "quente", WarmupScenario: "aquecimento-gestao"}, scenDir: dir, outDir: dir, log: io.Discard, baseURL: "http://app"}
			err := c.warmUpLevel(context.Background(), "fila", 20, "fila-20vus")
			if (err == nil) != ok {
				t.Fatalf("ok=%v err=%v", ok, err)
			}
			b, _ := os.ReadFile(filepath.Join(dir, "_lab_aquecimento-gestao_2.js"))
			if !strings.Contains(string(b), "executor: 'constant-vus', vus: 2, duration: '15s'") {
				t.Fatal("aquecimento não foi isolado")
			}
		})
	}
}

func TestMySQLLargeOutputDoesNotBlockWait(t *testing.T) {
	dir := t.TempDir()
	script := `#!/bin/sh
head -c 17000000 /dev/zero | tr '\000' x
printf '\n'
`
	os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0755)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	c := &runRunner{upload: &Upload{DB: "mysql"}, log: io.Discard}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	err := c.mysql(ctx, "SELECT teste", nil)
	if err == nil || !strings.Contains(err.Error(), "leitura da saída MySQL") {
		t.Fatalf("erro esperado do scanner: %v", err)
	}
	if time.Since(start) > 4*time.Second {
		t.Fatal("scanner ficou bloqueado até timeout")
	}
}
