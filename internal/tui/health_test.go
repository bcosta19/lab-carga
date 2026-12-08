package tui

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bcosta19/lab-carga/internal/lab"
	"github.com/bcosta19/lab-carga/internal/system"
)

func waitForBackup(t *testing.T, events <-chan Event) *Backup {
	t.Helper()
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	for {
		select {
		case event, ok := <-events:
			if !ok {
				t.Fatal("canal de eventos fechado")
			}
			if event.Type == "backup" {
				return event.Backup
			}
		case <-deadline.C:
			t.Fatal("evento de backup não recebido")
		}
	}
}

func TestSourcesPollHealth(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/saude":
			want := ""
			if r.URL.Query().Has("remota") {
				want = "Bearer remoto"
			}
			if r.Header.Get("Authorization") == want {
				fmt.Fprint(w, `{"ultimo_backup":{"feito_em":"2026-01-01","ok":true}}`)
				return
			}
			http.Error(w, "autorização inesperada", http.StatusUnauthorized)
		case "/sse":
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	sources := map[string]Source{
		"local":  LocalSource{Monitor: system.New(system.Config{}), Lab: &lab.Lab{}, HealthURL: server.URL + "/api/saude", Client: server.Client()},
		"remota": RemoteSource{URL: server.URL + "/sse", HealthURL: server.URL + "/api/saude?remota", Client: server.Client(), Header: http.Header{"Authorization": {"Bearer remoto"}}},
	}
	for name, source := range sources {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			events := source.Events(ctx)
			defer cancel()
			backup := waitForBackup(t, events)
			if backup == nil || backup.DoneAt != "2026-01-01" || !backup.OK {
				t.Fatalf("backup inesperado: %+v", backup)
			}
			cancel()
			for range events {
			}
		})
	}
}

func TestHealthPollerPreservesStateOnFailures(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch calls.Add(1) {
		case 1:
			fmt.Fprint(w, `{"ultimo_backup":{"feito_em":"antes","ok":false}}`)
		case 2:
			http.Error(w, "falha", http.StatusServiceUnavailable)
		case 3:
			fmt.Fprint(w, `{"ultimo_backup":`)
		case 4:
			fmt.Fprint(w, `{}`)
		default:
			fmt.Fprint(w, `{"ultimo_backup":null}`)
		}
	}))
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	out := make(chan Event, 10)
	done := startHealthPoller(ctx, out, server.URL, server.Client(), nil, 10*time.Millisecond)
	first := waitForBackup(t, out)
	if first == nil || first.DoneAt != "antes" || first.OK {
		t.Fatalf("backup inicial inesperado: %+v", first)
	}
	if next := waitForBackup(t, out); next != nil {
		t.Fatalf("esperava backup nulo após falhas, obtido: %+v", next)
	}
	if calls.Load() < 5 {
		t.Fatal("respostas inválidas não devem gerar eventos")
	}
	cancel()
	<-done
}
