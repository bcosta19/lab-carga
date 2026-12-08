package api

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/bcosta19/lab-carga/internal/lab"
)

func TestPanelPersistsWarmupProtocol(t *testing.T) {
	l, err := lab.LoadLab(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e := &lab.Upload{ID: "20261101-000000-teste-aquecimento", Project: "teste", DB: "mysql", Requester: "teste", Detection: lab.Detection{Scenarios: []string{"fila", "aquecimento-gestao"}, SuggestedPHP: "8.5", DockerPort: 80}}
	os.MkdirAll(l.UploadDir(e.ID), 0755)
	if err := l.SaveUpload(e); err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Join(l.UploadDir(e.ID), "cenarios"), 0755)
	for _, name := range []string{"fila", "aquecimento-gestao"} {
		os.WriteFile(filepath.Join(l.UploadDir(e.ID), "cenarios", name+".js"), []byte("export default function() {}"), 0644)
	}
	p := &panel{lab: l}
	req := httptest.NewRequest("GET", "/api/envios/"+e.ID+"/configuracao", nil)
	req.SetPathValue("id", e.ID)
	rec := httptest.NewRecorder()
	p.configuration(rec, req)
	var config struct {
		Params lab.Params `json:"parametros"`
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &config) != nil {
		t.Fatalf("configuration: HTTP %d body=%s", rec.Code, rec.Body.String())
	}
	par := config.Params
	par.Scenarios, par.Levels, par.Ramp = []string{"fila"}, []int{20}, 15
	par.Warmup, par.WarmupScenario = "quente", "aquecimento-gestao"
	body, _ := json.Marshal(runRequest{Params: par})
	req = httptest.NewRequest("POST", "/api/envios/"+e.ID+"/execucoes", bytes.NewReader(body))
	req.SetPathValue("id", e.ID)
	rec = httptest.NewRecorder()
	p.execute(rec, req)
	if rec.Code != 201 {
		t.Fatalf("request rejected: %d %s", rec.Code, rec.Body.String())
	}
	runs := l.ListRuns()
	if len(runs) != 1 || runs[0].Params.Warmup != "quente" || runs[0].Params.WarmupScenario != "aquecimento-gestao" {
		t.Fatal("protocol not persisted")
	}
}
