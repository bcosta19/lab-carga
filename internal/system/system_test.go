package system

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestNewInvalidCPUsBecomesWarning(t *testing.T) {
	m := New(Config{SystemCPUs: "4-2"})
	if len(m.warnings0) != 1 || !strings.Contains(m.warnings0[0], "cpus do sistema") {
		t.Fatalf("warnings0 = %q, quer aviso de cpus do sistema", m.warnings0)
	}
	m.sample(context.Background())
	s, ok := m.Latest()
	if !ok {
		t.Fatal("amostra não publicada mesmo com configuração inválida")
	}
	if len(s.Warnings) == 0 || !strings.Contains(s.Warnings[0], "cpus do sistema") {
		t.Errorf("Warnings = %q, quer aviso de cpus do sistema", s.Warnings)
	}
}

func TestHistoryRespectsLimit(t *testing.T) {
	m := New(Config{History: 3})
	if _, ok := m.Latest(); ok {
		t.Error("Latest deveria ser falsa antes da primeira amostra")
	}
	for i := int64(1); i <= 4; i++ {
		m.publish(Sample{UptimeSec: i + 6})
	}
	h := m.History()
	if len(h) != 3 {
		t.Fatalf("len(History) = %d, quer 3", len(h))
	}
	if h[0].UptimeSec != 8 || h[2].UptimeSec != 10 {
		t.Errorf("ordem do histórico = %d..%d, quer 8..10", h[0].UptimeSec, h[2].UptimeSec)
	}
	if u, _ := m.Latest(); u.UptimeSec != 10 {
		t.Errorf("Latest.UptimeSec = %d, quer 10", u.UptimeSec)
	}
}

func TestSubscribeDoesNotBlockAndCancels(t *testing.T) {
	m := New(Config{})
	slow, cancelSlow := m.Subscribe()
	fast, cancelFast := m.Subscribe()

	// The slow subscriber never reads: publish must still finish.
	done := make(chan struct{})
	go func() {
		for i := range 10 {
			m.publish(Sample{UptimeSec: int64(i)})
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("publicar bloqueou com assinante lento")
	}
	if got := len(fast); got != 2 {
		t.Errorf("buffer do assinante = %d, quer 2 (o resto é descartado)", got)
	}

	cancelSlow()
	cancelSlow() // second call must not close again
	cancelFast()
	m.publish(Sample{}) // after cancel, must not send on closed channel

	// Closed channel: range loop finishes after draining buffered items.
	end := make(chan struct{})
	go func() {
		for range slow {
		}
		for range fast {
		}
		close(end)
	}()
	select {
	case <-end:
	case <-time.After(2 * time.Second):
		t.Fatal("canal não foi fechado no cancelamento")
	}
}

func TestSampleRealCollection(t *testing.T) {
	dir := t.TempDir()
	m := New(Config{DataDir: dir})
	m.sample(context.Background())
	s, ok := m.Latest()
	if !ok {
		t.Fatal("nenhuma amostra publicada")
	}
	if s.Memory.Total == 0 {
		t.Error("memória total zero")
	}
	if s.Disk.Path != dir || s.Disk.Total == 0 {
		t.Errorf("disco = %+v, quer caminho %s e total > 0", s.Disk, dir)
	}
	if s.CPU.Total < 0 || s.CPU.Total > 100 {
		t.Errorf("CPU total = %v, fora de [0,100]", s.CPU.Total)
	}
	if s.Containers == nil {
		t.Error("Containers deveria ser slice vazio, não nil (JSON [])")
	}
	if len(s.Warnings) != 0 {
		t.Errorf("avisos inesperados: %q", s.Warnings)
	}
}
