package api

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/bcosta19/lab-carga/internal/lab"
)

func TestCompareAPI(t *testing.T) {
	l, err := lab.LoadLab(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	pr := &lab.Project{Name: "p", Repo: "/repo.git", DefaultBranch: "main", DB: "mysql"}
	if err := l.NewProject(pr); err != nil {
		t.Fatal(err)
	}
	upload := &lab.Upload{ID: "20260101-090000-p", Repository: pr.ID, Project: pr.Name, CreatedAt: time.Now()}
	if err := l.SaveUpload(upload); err != nil {
		t.Fatal(err)
	}
	for _, e := range []*lab.Run{
		{ID: "20260101-100000-a", Project: "p", Condition: "c", Commit: "abc", Status: lab.StatusDone},
		{ID: "20260101-100001-b", Project: "p", Condition: "c", Commit: "def", Status: lab.StatusDone},
		{ID: "20260101-100002-c", Project: "p", Condition: "c", Commit: "abc", Status: lab.StatusDone},
		{ID: "20260101-100003-d", Project: "p", Condition: "outra", Commit: "abc", Status: lab.StatusDone},
		{ID: "20260101-100004-e", Project: "p", Condition: "c", Commit: "abc", Status: lab.StatusDone},
	} {
		if e.ID != "20260101-100004-e" {
			e.Upload = upload.ID
		}
		if err := l.Save(e); err != nil {
			t.Fatal(err)
		}
		p95 := 100.0
		if e.ID == "20260101-100002-c" {
			p95 = 115
		}
		if e.ID == "20260101-100003-d" {
			p95 = 200
		}
		if e.ID == "20260101-100004-e" {
			p95 = 400 // same name, but an ad hoc run is not a project repetition
		}
		r := lab.Report{Scenarios: []*lab.ScenarioReport{{Name: "c", Levels: []*lab.LevelReport{{VUs: 10, P95: p95}}}}}
		b, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		if err := l.DB.SaveReport(e.ID, b); err != nil {
			t.Fatal(err)
		}
	}
	p := &panel{lab: l}
	for _, tc := range []struct {
		query  string
		status int
	}{
		{"?id=20260101-100001-b", 400},
		{"?id=20260101-100001-b&id=20260101-100001-b", 400},
		{"?id=a&id=b&id=c&id=d&id=e&id=f&id=g", 400},
		{"?id=20260101-100001-b&id=20260101-100000-a&id=20260101-100002-c", 200},
	} {
		w := httptest.NewRecorder()
		p.compare(w, httptest.NewRequest("GET", "/api/comparar"+tc.query, nil))
		if w.Code != tc.status {
			t.Errorf("%s: status %d, expected %d", tc.query, w.Code, tc.status)
		}
	}
	w := httptest.NewRecorder()
	p.compare(w, httptest.NewRequest("GET", "/api/comparar?id=20260101-100000-a&id=20260101-100001-b", nil))
	var response struct {
		Comparison lab.Comparison `json:"comparacao"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.Comparison.Runs[0].ID != "20260101-100000-a" || response.Comparison.Scenarios[0].Rows[0].Noise != 15 {
		t.Errorf("incorrect comparison: %+v", response.Comparison)
	}
}
