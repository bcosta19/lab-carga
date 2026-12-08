package tui

import (
	"context"

	"github.com/bcosta19/lab-carga/internal/lab"
	"github.com/bcosta19/lab-carga/internal/system"
	tea "github.com/charmbracelet/bubbletea"
)

// Model is a Bubble Tea model that receives updates from a Source.
type Model struct {
	source     Source
	ctx        context.Context
	cancel     context.CancelFunc
	events     <-chan Event
	info       Info
	state      lab.MonitorState
	history    []system.Sample
	backup     *Backup
	connection string
	visible    [6]bool
	width      int
	height     int
	scroll     int
	theme      int
	sortOrder  string
}

// Close cancels the source, including when the program exits without pressing q.
func (m *Model) Close() { m.cancel() }

// New creates a model ready for tea.NewProgram. The source is started in Init.
func New(source Source) *Model {
	ctx, cancel := context.WithCancel(context.Background())
	return &Model{
		source:     source,
		ctx:        ctx,
		cancel:     cancel,
		visible:    [6]bool{true, true, true, true, true, true},
		width:      80,
		connection: "conectando",
		sortOrder:  "cpu",
	}
}

type eventMsg struct {
	event Event
	open  bool
}

func waitEvent(ch <-chan Event) tea.Cmd {
	return func() tea.Msg { e, ok := <-ch; return eventMsg{e, ok} }
}

func (m *Model) Init() tea.Cmd {
	if m.source == nil {
		return nil
	}
	m.events = m.source.Events(m.ctx)
	return waitEvent(m.events)
}

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch v := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = max(1, v.Width)
		m.height = max(1, v.Height)
	case tea.KeyMsg:
		switch v.String() {
		case "q", "ctrl+c":
			m.cancel()
			return m, tea.Quit
		case "t":
			m.theme = (m.theme + 1) % 3
		case "n":
			m.sortOrder = "nome"
		case "c":
			m.sortOrder = "cpu"
		case "v":
			m.sortOrder = "memoria"
		case "j", "down":
			m.scroll++
		case "k", "up":
			m.scroll = max(0, m.scroll-1)
		case "1", "2", "3", "4", "5", "6":
			i := int(v.String()[0] - '1')
			m.visible[i] = !m.visible[i]
		}
	case eventMsg:
		if !v.open {
			m.connection = "desconectado"
			return m, nil
		}
		e := v.event
		switch e.Type {
		case "info":
			m.info = e.Info
		case "estado":
			m.state = e.State
		case "conexao":
			m.connection = e.Connection
		case "backup":
			m.backup = e.Backup
		case "historico":
			m.history = e.History
			if len(m.history) > 300 {
				m.history = m.history[len(m.history)-300:]
			}
		case "amostra":
			if len(m.history) > 0 && m.history[len(m.history)-1].At.Equal(e.Sample.At) {
				m.history[len(m.history)-1] = e.Sample
			} else {
				m.history = append(m.history, e.Sample)
				if len(m.history) > 300 {
					m.history = m.history[1:]
				}
			}
		}
		return m, waitEvent(m.events)
	}
	return m, nil
}
