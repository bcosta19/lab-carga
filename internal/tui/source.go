// Package tui renders the live monitor in local or remote terminals.
package tui

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/bcosta19/lab-carga/internal/lab"
	"github.com/bcosta19/lab-carga/internal/system"
	"github.com/bcosta19/lab-carga/internal/version"
)

// Info holds static metadata sent by the monitor.
type Info struct {
	system.Info
	Version string `json:"versao"`
	Commit  string `json:"commit"`
	Date    string `json:"data"`
}

// Event represents an update from a Source. Only the field matching Type is populated.
type Event struct {
	Type       string
	Info       Info
	History    []system.Sample
	Sample     system.Sample
	State      lab.MonitorState
	Connection string
	Backup     *Backup
}

// Backup describes the most recent backup execution.
type Backup struct {
	DoneAt string `json:"feito_em"`
	OK     bool   `json:"ok"`
}

// Source publishes events until the context is canceled; it must close the channel on exit.
type Source interface {
	Events(context.Context) <-chan Event
}

// LocalSource connects directly to an already started monitor and lab instance.
type LocalSource struct {
	Monitor   *system.Monitor
	Lab       *lab.Lab
	HealthURL string
	Client    *http.Client
}

func (s LocalSource) Events(ctx context.Context) <-chan Event {
	out := make(chan Event, 16)
	go func() {
		defer close(out)
		if s.Monitor == nil || s.Lab == nil {
			sendEvent(ctx, out, Event{Type: "conexao", Connection: "indisponível"})
			return
		}
		healthCtx, stopHealth := context.WithCancel(ctx)
		healthDone := startHealthPoller(healthCtx, out, s.HealthURL, s.Client, nil, 30*time.Second)
		defer func() { stopHealth(); <-healthDone }()
		samples, cancelSamples := s.Monitor.Subscribe()
		defer cancelSamples()
		events, cancelEvents := s.Lab.SubscribeEvents("")
		defer cancelEvents()
		info := Info{Info: s.Monitor.Info(), Version: version.Version, Commit: version.Commit, Date: version.Date}
		for _, e := range []Event{
			{Type: "conexao", Connection: "ao vivo"},
			{Type: "info", Info: info},
			{Type: "historico", History: s.Monitor.History()},
			{Type: "estado", State: s.Lab.LiveState()},
		} {
			if !sendEvent(ctx, out, e) {
				return
			}
		}
		for {
			select {
			case <-ctx.Done():
				return
			case a, ok := <-samples:
				if !ok || !sendEvent(ctx, out, Event{Type: "amostra", Sample: a}) || !sendEvent(ctx, out, Event{Type: "estado", State: s.Lab.LiveState()}) {
					return
				}
			case e, ok := <-events:
				if !ok {
					return
				}
				if e.Log == nil && !sendEvent(ctx, out, Event{Type: "estado", State: s.Lab.LiveState()}) {
					return
				}
			}
		}
	}()
	return out
}

func sendEvent(ctx context.Context, out chan<- Event, e Event) bool {
	select {
	case out <- e:
		return true
	case <-ctx.Done():
		return false
	}
}

// RemoteSource consumes a full SSE URL. Client may hold an authenticated cookie
// jar; Header allows supplying e.g. an internal bearer token.
// Reconnections are automatic until the context is canceled.
type RemoteSource struct {
	HealthURL string
	URL       string
	Client    *http.Client
	Header    http.Header
}

func (s RemoteSource) Events(ctx context.Context) <-chan Event {
	out := make(chan Event, 16)
	go func() {
		defer close(out)
		healthCtx, stopHealth := context.WithCancel(ctx)
		healthDone := startHealthPoller(healthCtx, out, s.HealthURL, s.Client, s.Header, 30*time.Second)
		defer func() { stopHealth(); <-healthDone }()
		client := s.Client
		if client == nil {
			client = http.DefaultClient
		}
		for {
			if !sendEvent(ctx, out, Event{Type: "conexao", Connection: "conectando"}) {
				return
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.URL, nil)
			if err == nil {
				req.Header = s.Header.Clone()
				if req.Header == nil {
					req.Header = make(http.Header)
				}
				req.Header.Set("Accept", "text/event-stream")
				var resp *http.Response
				resp, err = client.Do(req)
				if err == nil {
					if resp.StatusCode == http.StatusOK && strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
						if sendEvent(ctx, out, Event{Type: "conexao", Connection: "ao vivo"}) {
							err = readSSE(ctx, resp.Body, out)
						}
					} else {
						err = fmt.Errorf("SSE: HTTP %s", resp.Status)
					}
					resp.Body.Close()
				}
			}
			if ctx.Err() != nil {
				return
			}
			msg := "reconectando"
			if err != nil {
				msg += ": " + err.Error()
			}
			if !sendEvent(ctx, out, Event{Type: "conexao", Connection: msg}) {
				return
			}
			t := time.NewTimer(2 * time.Second)
			select {
			case <-ctx.Done():
				t.Stop()
				return
			case <-t.C:
			}
		}
	}()
	return out
}

// startHealthPoller publishes only valid responses, preserving the last known
// state when polling fails.
func startHealthPoller(ctx context.Context, out chan<- Event, addr string, client *http.Client, header http.Header, interval time.Duration) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		if addr == "" {
			return
		}
		if client == nil {
			client = http.DefaultClient
		}
		poll := func() {
			reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, addr, nil)
			if err != nil {
				return
			}
			req.Header = header.Clone()
			resp, err := client.Do(req)
			if err != nil {
				return
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				return
			}
			var data struct {
				LastBackup json.RawMessage `json:"ultimo_backup"`
			}
			if json.NewDecoder(resp.Body).Decode(&data) != nil || len(data.LastBackup) == 0 {
				return
			}
			var backup *Backup
			if json.Unmarshal(data.LastBackup, &backup) != nil {
				return
			}
			sendEvent(ctx, out, Event{Type: "backup", Backup: backup})
		}
		poll()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				poll()
			}
		}
	}()
	return done
}

// readSSE accepts multi-line data fields and ignores comments and unknown events.
func readSSE(ctx context.Context, r interface{ Read([]byte) (int, error) }, out chan<- Event) error {
	s := bufio.NewScanner(r)
	s.Buffer(make([]byte, 4096), 8<<20)
	name := ""
	var data []string
	for s.Scan() {
		line := strings.TrimSuffix(s.Text(), "\r")
		if line == "" {
			if len(data) > 0 {
				e := Event{Type: name}
				b := []byte(strings.Join(data, "\n"))
				var err error
				switch name {
				case "info":
					err = json.Unmarshal(b, &e.Info)
				case "historico":
					err = json.Unmarshal(b, &e.History)
				case "amostra":
					err = json.Unmarshal(b, &e.Sample)
				case "estado":
					err = json.Unmarshal(b, &e.State)
				default:
					name = ""
					data = nil
					continue
				}
				if err != nil {
					return fmt.Errorf("evento %s inválido: %w", name, err)
				}
				if !sendEvent(ctx, out, e) {
					return ctx.Err()
				}
			}
			name = ""
			data = nil
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		field, val, _ := strings.Cut(line, ":")
		val = strings.TrimPrefix(val, " ")
		switch field {
		case "event":
			name = val
		case "data":
			data = append(data, val)
		}
	}
	return s.Err()
}
