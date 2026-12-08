package tui

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/bcosta19/lab-carga/internal/lab"
	"github.com/bcosta19/lab-carga/internal/system"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

func TestGoldenRender(t *testing.T) {
	m := New(nil)
	defer m.cancel()
	m.width = 40
	m.visible = [6]bool{false, false, false, true, false, false}
	m.history = []system.Sample{{At: time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)}}
	// Fixed golden output for a sample without containers in a 40-column terminal.
	golden := "lab-carga top  conectando\n" +
		"1-6 caixas · j/k · t tema · q sair\n" +
		"╭─┤ ⁴containers ├" + strings.Repeat("─", 22) + "╮\n" +
		"│ " + fmt.Sprintf("%-37s", "Nenhum container acompanhado.") + "│\n" +
		"╰" + strings.Repeat("─", 38) + "╯\n"
	if got := m.View(); got != golden {
		t.Fatalf("renderização diferente do golden\nobtido: %q\nesperado: %q", got, golden)
	}
}

func TestTerminalRenderingSanitizesExternalFields(t *testing.T) {
	previous := lipgloss.DefaultRenderer()
	t.Cleanup(func() { lipgloss.SetDefaultRenderer(previous) })
	renderer := lipgloss.NewRenderer(nil)
	renderer.SetColorProfile(termenv.TrueColor)
	lipgloss.SetDefaultRenderer(renderer)

	// C0, C1, invalid UTF-8 and direction changes should be visible only as
	// replacement characters, not passed through to the terminal.
	bad := "á\x1b[2J\x07\r\n\t\u009b\u202e\xff"
	run := &lab.Run{
		Requester: "usuário" + bad, Project: "projeto" + bad, Branch: "ramo" + bad, Commit: "\x1bgit",
		Steps:     []lab.Step{{Name: "etapa" + bad, Status: lab.StepRunning}},
		CreatedAt: time.Now(),
	}
	m := New(nil)
	defer m.Close()
	m.connection = "conexão" + bad
	m.info = Info{Version: "versão" + bad, Commit: "\x1bsha"}
	m.backup = &Backup{DoneAt: "backup" + bad}
	m.state = lab.MonitorState{
		Current: &lab.MonitorRun{Run: run},
		Queue:   []lab.MonitorQueueItem{{Run: run, Position: 1}},
	}
	m.history = []system.Sample{{
		Containers: []system.Container{{Name: "container" + bad}},
		K6:         system.K6{Active: true, DurationMetric: "métrica" + bad},
	}}
	m.visible[0], m.visible[1] = false, false
	got := m.View()
	if !utf8.ValidString(got) || strings.ContainsAny(got, "\x07\r\t\u009b\u202e") || strings.Contains(got, "\x1b[2J") || strings.Contains(got, "\x1bgit") || strings.Contains(got, "\x1bsha") {
		t.Fatalf("terminal received external controls: %q", got)
	}
	if !strings.Contains(got, "conexãoá�[2J"+strings.Repeat("�", 7)) {
		t.Fatalf("connection text introduced a terminal control or broken line: %q", got)
	}
	for _, text := range []string{"conexãoá�", "usuárioá�", "projetoá�", "ramoá�", "etapaá�", "métricaá�", "containerá�", "versãoá�", "backupá�", "�git", "�sha"} {
		if !strings.Contains(got, text) {
			t.Errorf("missing safe text %q in %q", text, got)
		}
	}
	if !strings.Contains(got, "\x1b[38;2;") {
		t.Fatal("terminal styling was lost")
	}
}

func TestShortcuts(t *testing.T) {
	m := New(nil)
	defer m.cancel()
	m.Update(tea.WindowSizeMsg{Width: 43})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("1")})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("t")})
	if m.width != 43 || m.visible[0] || m.theme != 1 {
		t.Fatalf("atalhos: largura=%d visível=%v tema=%d", m.width, m.visible[0], m.theme)
	}
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("q")})
	if cmd == nil || m.ctx.Err() == nil {
		t.Fatal("q deve cancelar a fonte e encerrar")
	}
}

func TestReadSSE(t *testing.T) {
	ctx := context.Background()
	out := make(chan Event, 4)
	data := ": ping\n\nevent: info\ndata: {\"hostname\":\"laboratorio\",\ndata: \"versao\":\"1\"}\n\nevent: amostra\ndata: {\"cpu\":{\"total\":42}}\n\nevent: ignorado\ndata: {}\n\n"
	if err := readSSE(ctx, strings.NewReader(data), out); err != nil {
		t.Fatal(err)
	}
	info := <-out
	sample := <-out
	if info.Info.Hostname != "laboratorio" || info.Info.Version != "1" || sample.Sample.CPU.Total != 42 || len(out) != 0 {
		t.Fatalf("eventos inválidos: %+v %+v", info, sample)
	}
}
