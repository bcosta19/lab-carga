package api

import (
	"encoding/json"
	"net/http"

	"github.com/bcosta19/lab-carga/internal/system"
	"github.com/bcosta19/lab-carga/internal/version"
)

// live streams machine and queue state to authenticated users.
func (p *panel) live(w http.ResponseWriter, r *http.Request) {
	if p.monitor == nil {
		http.Error(w, "monitor indisponível", http.StatusServiceUnavailable)
		return
	}
	samples, cancelSamples := p.monitor.Subscribe()
	defer cancelSamples()
	events, cancelEvents := p.lab.SubscribeEvents("")
	defer cancelEvents()
	sse := p.startSSE(w, r)
	if sse == nil {
		return
	}
	defer sse.close()
	send := func(name string, value any) error {
		data, err := json.Marshal(value)
		if err != nil {
			return err
		}
		return sse.send(name, "", data)
	}
	state := func() error { return send("estado", p.lab.LiveState()) }
	info := struct {
		system.Info
		Version string `json:"versao"`
		Commit  string `json:"commit"`
		Date    string `json:"data"`
	}{p.monitor.Info(), version.Version, version.Commit, version.Date}
	if send("info", info) != nil || send("historico", p.monitor.History()) != nil || state() != nil {
		return
	}
	for {
		select {
		case <-r.Context().Done():
			return
		case <-p.done:
			return
		case <-sse.revalidation():
			if !sse.authorized() {
				return
			}
		case sample, ok := <-samples:
			if !ok || send("amostra", sample) != nil || state() != nil {
				return
			}
		case event, ok := <-events:
			if !ok {
				return
			}
			if event.Log == nil && state() != nil {
				return
			}
		}
	}
}
