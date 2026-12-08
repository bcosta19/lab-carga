package api

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/bcosta19/lab-carga/internal/lab"
)

// What the form shows for the built-in hypothesis must be exactly what executes,
// even with a previous run's different resources and toggles.
func TestHomologAssumptionShownAndExecuted(t *testing.T) {
	l, err := lab.LoadLab(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.DB.Close() })
	u := &lab.Upload{ID: "20261116-160000-homolog", Project: "teste", DB: "pgsql"}
	root := l.UploadDir(u.ID)
	for _, dir := range []string{"codigo", "cenarios"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0755); err != nil {
			t.Fatal(err)
		}
	}
	for name, content := range map[string]string{
		"codigo/composer.json": `{"require":{"php":"^8.4","laravel/framework":"^11.0"}}`,
		"codigo/Dockerfile":    "FROM php:8.4-apache\nEXPOSE 80\n",
		"cenarios/login.js":    "export default function() {}",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.SaveUpload(u); err != nil {
		t.Fatal(err)
	}
	p := &panel{lab: l}
	req := httptest.NewRequest("GET", "/", nil)
	req.SetPathValue("id", u.ID)
	rec := httptest.NewRecorder()
	p.configuration(rec, req)
	var config struct {
		Params   lab.Params            `json:"parametros"`
		Options  configOptions         `json:"opcoes"`
		Variants map[string]lab.Params `json:"variantes"`
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &config) != nil {
		t.Fatalf("configuração: %d %s", rec.Code, rec.Body.String())
	}
	v, ok := config.Variants["homolog-suposicao"]
	if !ok || v.AppMem != "500m" || !slices.Contains(config.Options.Memories, "500m") {
		t.Fatalf("a hipótese exibida precisa preservar 500m: %+v", config)
	}
	par := config.Params
	par.Variant, par.AppCPU, par.AppMem, par.NoJIT, par.NoKeepAlive = "homolog-suposicao", "4", "4g", true, true
	body, err := json.Marshal(runRequest{Params: par})
	if err != nil {
		t.Fatal(err)
	}
	req = httptest.NewRequest("POST", "/", bytes.NewReader(body))
	req.SetPathValue("id", u.ID)
	rec = httptest.NewRecorder()
	p.execute(rec, req)
	runs := l.ListRuns()
	if rec.Code != 201 || len(runs) != 1 {
		t.Fatalf("execução: %d %s", rec.Code, rec.Body.String())
	}
	actual := runs[0].Params
	if actual.AppCPU != v.AppCPU || actual.AppMem != v.AppMem || actual.Environment != v.Environment || actual.NoJIT || actual.NoKeepAlive || actual.VariantNote == "" {
		t.Fatalf("o ambiente executado diverge da hipótese exibida: %+v / %+v", actual, v)
	}
}
