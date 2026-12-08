package system

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const sampleK6Status = `{"data":{"type":"status","id":"default","attributes":{
	"paused":false,"stopped":false,"running":true,"tainted":false,"canceled":false,
	"vus":12,"vus-max":50}}}`

const sampleK6Metrics = `{"data":[
	{"id":"http_reqs","type":"metrics","attributes":{"type":"counter","sample":{"count":4000,"rate":200}}},
	{"id":"iterations","type":"metrics","attributes":{"type":"counter","sample":{"count":900,"rate":45}}},
	{"id":"http_req_failed","type":"metrics","attributes":{"type":"rate","sample":{"rate":0.025,"passes":975,"fails":25}}},
	{"id":"http_req_duration","type":"metrics","attributes":{"type":"trend","sample":{"avg":120.5,"p(90)":200,"p(95)":250}}}
]}`

func TestParseK6(t *testing.T) {
	r, err := parseK6([]byte(sampleK6Status), []byte(sampleK6Metrics))
	if err != nil {
		t.Fatal(err)
	}
	if !r.running || r.vus != 12 || r.maxVUs != 50 {
		t.Errorf("status = %+v", r)
	}
	if r.requests != 4000 || r.iterations != 900 {
		t.Errorf("contadores = %d reqs, %d iterações", r.requests, r.iterations)
	}
	if !near(r.failure, 2.5) {
		t.Errorf("falha = %v, quer 2.5", r.failure)
	}
	if r.durationMetric != "p(95)" || !near(r.durationMs, 250) {
		t.Errorf("duração = %v %s, quer 250 p(95)", r.durationMs, r.durationMetric)
	}
}

func TestParseK6Degrades(t *testing.T) {
	// Without p(95) and p(90), falls back to avg; missing VUs in status come from the vus metric.
	status := `{"data":{"attributes":{"running":true,"vus-max":5}}}`
	metrics := `{"data":[
		{"id":"vus","attributes":{"type":"gauge","sample":{"value":3}}},
		{"id":"http_req_duration","attributes":{"type":"trend","sample":{"avg":80}}}
	]}`
	r, err := parseK6([]byte(status), []byte(metrics))
	if err != nil {
		t.Fatal(err)
	}
	if r.vus != 3 || r.durationMetric != "avg" || !near(r.durationMs, 80) {
		t.Errorf("leitura degradada = %+v", r)
	}
	// With no metrics yet, returns zeros and no error.
	r, err = parseK6([]byte(status), []byte(`{"data":[]}`))
	if err != nil || r.requests != 0 || r.durationMetric != "" {
		t.Errorf("sem métricas = %+v, %v", r, err)
	}
}

func TestParseK6InvalidJSON(t *testing.T) {
	if _, err := parseK6([]byte("não é json"), []byte(`{"data":[]}`)); err == nil {
		t.Error("status inválido deveria dar erro")
	}
}

func TestCollectK6RatesAndInactive(t *testing.T) {
	reqs := "4000"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/status":
			w.Write([]byte(sampleK6Status))
		case "/v1/metrics":
			w.Write([]byte(strings.Replace(sampleK6Metrics, `"count":4000`, `"count":`+reqs, 1)))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := newK6Client(strings.TrimPrefix(srv.URL, "http://"))
	t0 := time.Now()
	k := c.collect(context.Background(), t0)
	if !k.Active || !k.Running || k.VUs != 12 {
		t.Fatalf("primeira coleta = %+v", k)
	}
	if k.ReqPerSec != 0 {
		t.Errorf("primeira taxa = %v, quer 0", k.ReqPerSec)
	}

	reqs = "4500"
	k = c.collect(context.Background(), t0.Add(2*time.Second))
	if !near(k.ReqPerSec, 250) {
		t.Errorf("taxa de reqs = %v, quer 250", k.ReqPerSec)
	}

	// API down: k6 inactive, no warning, and zeroed counters.
	srv.Close()
	k = c.collect(context.Background(), t0.Add(3*time.Second))
	if k != (K6{}) {
		t.Errorf("k6 fora = %+v, quer zero", k)
	}
	if c.prev.ok {
		t.Error("estado anterior deveria ser descartado quando o k6 sai")
	}
}
