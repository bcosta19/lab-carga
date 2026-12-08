package system

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

// Short timeout: k6 runs on the same host; if it does not respond within 1s it
// is not active, and waiting longer would only delay the sample.
const k6Timeout = time.Second

// Read limit: the k6 metrics payload fits well below this threshold.
const k6BodyLimit = 1 << 20

// k6Client reads the k6 REST API (/v1/status and /v1/metrics). Only used by
// Start's goroutine.
type k6Client struct {
	http *http.Client
	base string
	prev k6Prev
}

// k6Prev stores counters from the previous reading to compute rates.
type k6Prev struct {
	ok         bool
	at         time.Time
	requests   uint64
	iterations uint64
}

func newK6Client(addr string) *k6Client {
	return &k6Client{http: &http.Client{Timeout: k6Timeout}, base: "http://" + addr}
}

// collect fetches status and metrics. Any failure means k6 is inactive: returns
// K6{} without warning, since that is the normal state outside a test.
func (c *k6Client) collect(ctx context.Context, now time.Time) K6 {
	status, err := c.fetch(ctx, "/v1/status")
	if err != nil {
		c.prev = k6Prev{}
		return K6{}
	}
	metrics, err := c.fetch(ctx, "/v1/metrics")
	if err != nil {
		c.prev = k6Prev{}
		return K6{}
	}
	r, err := parseK6(status, metrics)
	if err != nil {
		c.prev = k6Prev{}
		return K6{}
	}

	k := K6{
		Active:         true,
		Running:        r.running,
		VUs:            r.vus,
		MaxVUs:         r.maxVUs,
		Requests:       r.requests,
		DurationMs:     r.durationMs,
		DurationMetric: r.durationMetric,
		FailurePercent: r.failure,
		Iterations:     r.iterations,
	}
	dt := now.Sub(c.prev.at).Seconds()
	if c.prev.ok {
		k.ReqPerSec = rate(r.requests, c.prev.requests, dt)
		k.IterationsPerSec = rate(r.iterations, c.prev.iterations, dt)
	}
	c.prev = k6Prev{ok: true, at: now, requests: r.requests, iterations: r.iterations}
	return k
}

func (c *k6Client) fetch(ctx context.Context, path string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("k6 %s: %s", path, resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, k6BodyLimit))
}

// k6Reading holds values extracted from k6 JSON before becoming K6.
type k6Reading struct {
	running        bool
	vus            int
	maxVUs         int
	requests       uint64
	iterations     uint64
	durationMs     float64
	durationMetric string
	failure        float64
}

// k6Status is the subset of /v1/status. vus is a pointer to distinguish "absent"
// from zero, since zero is a valid value when a test is paused or stopped.
type k6Status struct {
	Data struct {
		Attributes struct {
			Running bool `json:"running"`
			VUs     *int `json:"vus"`
			VUsMax  int  `json:"vus-max"`
		} `json:"attributes"`
	} `json:"data"`
}

// k6Metrics is the subset of /v1/metrics: each metric carries its accumulated sample.
type k6Metrics struct {
	Data []struct {
		ID         string `json:"id"`
		Attributes struct {
			Type   string         `json:"type"`
			Sample map[string]any `json:"sample"`
		} `json:"attributes"`
	} `json:"data"`
}

// parseK6 extracts numbers from status and metrics. Missing metrics default to zero:
// k6 only creates a metric after its first sample.
func parseK6(statusJSON, metricsJSON []byte) (k6Reading, error) {
	var st k6Status
	if err := json.Unmarshal(statusJSON, &st); err != nil {
		return k6Reading{}, fmt.Errorf("status do k6: %w", err)
	}
	var me k6Metrics
	if err := json.Unmarshal(metricsJSON, &me); err != nil {
		return k6Reading{}, fmt.Errorf("métricas do k6: %w", err)
	}

	r := k6Reading{
		running: st.Data.Attributes.Running,
		maxVUs:  st.Data.Attributes.VUsMax,
	}
	if st.Data.Attributes.VUs != nil {
		r.vus = *st.Data.Attributes.VUs
	}

	byID := map[string]map[string]any{}
	for _, m := range me.Data {
		byID[m.ID] = m.Attributes.Sample
	}
	if st.Data.Attributes.VUs == nil {
		if v, ok := number(byID["vus"], "value"); ok {
			r.vus = int(v)
		}
	}
	if v, ok := number(byID["http_reqs"], "count"); ok {
		r.requests = uint64(v)
	}
	if v, ok := number(byID["iterations"], "count"); ok {
		r.iterations = uint64(v)
	}
	if v, ok := number(byID["http_req_failed"], "rate"); ok {
		r.failure = v * 100
	} else if v, ok := number(byID["http_req_failed"], "value"); ok {
		r.failure = v * 100
	}
	// p(95) is the standard latency percentile; fall back to avg only when the trend lacks percentiles.
	for _, key := range []string{"p(95)", "p(90)", "avg"} {
		if v, ok := number(byID["http_req_duration"], key); ok {
			r.durationMs = v
			r.durationMetric = key
			break
		}
	}
	return r, nil
}

// number reads a numeric field from sample. Returns false if absent or non-float64.
func number(sample map[string]any, key string) (float64, bool) {
	v, ok := sample[key].(float64)
	return v, ok
}
