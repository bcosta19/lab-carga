package tui

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/bcosta19/lab-carga/internal/system"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

func (m *Model) View() string {
	palettes := [][2]string{{"#8bd5a7", "#58b6aa"}, {"#f5a9cb", "#a78bfa"}, {"#a6da95", "#91b4d5"}}
	palette := palettes[m.theme]
	header := lipgloss.NewStyle().Foreground(lipgloss.Color(palette[0])).Bold(true).Render("lab-carga top") + "  " + terminalText(m.connection)
	help := "1-6 caixas · j/k · t tema · q sair"
	if len(m.history) == 0 {
		return header + "\n" + help + "\nAguardando dados do monitor…\n"
	}
	s := m.history[len(m.history)-1]
	width := max(8, m.width)
	var content string
	if width >= 100 {
		height := m.height
		if height < 30 {
			height = 40
		}
		available := height - 2
		h1 := max(9, available*3/10)
		h2 := max(10, available*35/100)
		h3 := max(8, available-h1-h2)
		left := width / 2
		right := width - left
		var rows []string
		if m.visible[0] {
			rows = append(rows, panelBox("¹cpu", m.cpuPanel(s, width-4, h1-2), width, h1, palette[1]))
		}
		l, r := "", ""
		if m.visible[1] {
			l = panelBox("²memória · disco · rede", m.resourcesPanel(s, left-4), left, h2, palette[1])
		}
		if m.visible[2] {
			r = panelBox("³teste em execução", m.testPanel(s, right-4), right, h2, palette[1])
		}
		if l != "" || r != "" {
			if l == "" {
				r = panelBox("³teste em execução", m.testPanel(s, width-4), width, h2, palette[1])
				rows = append(rows, r)
			} else if r == "" {
				rows = append(rows, panelBox("²memória · disco · rede", m.resourcesPanel(s, width-4), width, h2, palette[1]))
			} else {
				rows = append(rows, lipgloss.JoinHorizontal(lipgloss.Top, l, r))
			}
		}
		l, r = "", ""
		if m.visible[3] {
			l = panelBox("⁴containers", m.containersPanel(s, left-4), left, h3, palette[1])
		}
		if m.visible[4] && m.visible[5] {
			hf := h3 / 2
			r = panelBox("⁵fila", m.queuePanel(), right, hf, palette[1]) + "\n" + panelBox("⁶backup · versão", m.versionPanel(), right, h3-hf, palette[1])
		} else if m.visible[4] {
			r = panelBox("⁵fila", m.queuePanel(), right, h3, palette[1])
		} else if m.visible[5] {
			r = panelBox("⁶backup · versão", m.versionPanel(), right, h3, palette[1])
		}
		if l != "" && r != "" {
			rows = append(rows, lipgloss.JoinHorizontal(lipgloss.Top, l, r))
		} else if l != "" {
			rows = append(rows, l)
		} else if r != "" {
			rows = append(rows, r)
		}
		content = strings.Join(rows, "\n")
	} else {
		// On narrow screens, each box spans the full width and the content scrolls.
		var blocks []string
		if m.visible[0] {
			blocks = append(blocks, panelBox("¹cpu", m.cpuPanel(s, width-4, 9), width, 0, palette[1]))
		}
		if m.visible[1] {
			blocks = append(blocks, panelBox("²memória · disco · rede", m.resourcesPanel(s, width-4), width, 0, palette[1]))
		}
		if m.visible[2] {
			blocks = append(blocks, panelBox("³teste em execução", m.testPanel(s, width-4), width, 0, palette[1]))
		}
		if m.visible[3] {
			blocks = append(blocks, panelBox("⁴containers", m.containersPanel(s, width-4), width, 0, palette[1]))
		}
		if m.visible[4] {
			blocks = append(blocks, panelBox("⁵fila", m.queuePanel(), width, 0, palette[1]))
		}
		if m.visible[5] {
			blocks = append(blocks, panelBox("⁶backup · versão", m.versionPanel(), width, 0, palette[1]))
		}
		content = strings.Join(blocks, "\n")
	}
	lines := strings.Split(content, "\n")
	if m.height > 2 && len(lines) > m.height-2 {
		start := min(m.scroll, len(lines)-(m.height-2))
		lines = lines[start : start+m.height-2]
	}
	return ansi.Truncate(header, width, "") + "\n" + ansi.Truncate(help, width, "") + "\n" + strings.Join(lines, "\n") + "\n"
}

// panelBox preserves width even with ANSI sequences and embeds the title in the top border.
func panelBox(title, content string, width, height int, color string) string {
	width = max(8, width)
	top := "─┤ " + title + " ├"
	top = ansi.Truncate(top, width-2, "")
	border := lipgloss.NewStyle().Foreground(lipgloss.Color(color))
	lines := strings.Split(strings.TrimSuffix(content, "\n"), "\n")
	if height > 0 {
		n := max(0, height-2)
		if len(lines) > n {
			lines = lines[:n]
		}
		for len(lines) < n {
			lines = append(lines, "")
		}
	}
	var b strings.Builder
	b.WriteString(border.Render("╭" + top + strings.Repeat("─", max(0, width-2-lipgloss.Width(top))) + "╮"))
	for _, line := range lines {
		line = ansi.Truncate(line, width-4, "")
		b.WriteByte('\n')
		b.WriteString(border.Render("│"))
		b.WriteByte(' ')
		b.WriteString(line)
		b.WriteString(strings.Repeat(" ", max(0, width-3-lipgloss.Width(line))))
		b.WriteString(border.Render("│"))
	}
	b.WriteByte('\n')
	b.WriteString(border.Render("╰" + strings.Repeat("─", width-2) + "╯"))
	return b.String()
}

func formatBytes(v float64) string {
	units := []string{"B", "KiB", "MiB", "GiB", "TiB", "PiB"}
	i := 0
	for v >= 1024 && i < len(units)-1 {
		v /= 1024
		i++
	}
	return fmt.Sprintf("%.1f %s", v, units[i])
}

// terminalText is for external fields, not composed output that contains our
// own ANSI styles. Invalid UTF-8 and control characters cannot reach the terminal.
func terminalText(s string) string {
	unsafe := func(r rune) bool {
		return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) || r == '\u2028' || r == '\u2029'
	}
	for i, r := range s {
		if unsafe(r) || (r == utf8.RuneError && !strings.HasPrefix(s[i:], "\uFFFD")) {
			var b strings.Builder
			b.Grow(len(s))
			b.WriteString(s[:i])
			for _, r := range s[i:] {
				if unsafe(r) {
					r = utf8.RuneError
				}
				b.WriteRune(r)
			}
			return b.String()
		}
	}
	return s
}

func shortHash(s string) string {
	count := 0
	for i := range s {
		if count == 7 {
			return terminalText(s[:i])
		}
		count++
	}
	return terminalText(s)
}

func (m *Model) series(fn func(system.Sample) float64) []float64 {
	v := make([]float64, len(m.history))
	for i, s := range m.history {
		v[i] = fn(s)
	}
	return v
}

func (m *Model) cpuPanel(s system.Sample, width, height int) string {
	if width < 45 {
		width = 45
	}
	left := width * 48 / 100
	right := width - left - 1
	chart := brailleChart(m.series(func(s system.Sample) float64 { return s.CPU.Total }), left, max(2, min(5, height-3)), 100, false)
	side := []string{fmt.Sprintf("CPU %5.1f%%  carga %.2f %.2f %.2f", s.CPU.Total, s.Load[0], s.Load[1], s.Load[2])}
	side = append(side, strings.Split(chart, "\n")...)
	side = append(side, fmt.Sprintf("uptime %s", (time.Duration(s.UptimeSec)*time.Second).String()))
	groups := fmt.Sprintf("sis %4.0f%%  amb %4.0f%%  k6 %4.0f%%", s.CPU.System.Average, s.CPU.Target.Average, s.CPU.Generator.Average)
	cores := []string{groups}
	cols := max(1, min(4, right/16))
	cellWidth := max(12, (right-cols+1)/cols)
	for i := 0; i < len(s.CPU.Cores); i += cols {
		var b strings.Builder
		for j := i; j < min(i+cols, len(s.CPU.Cores)); j++ {
			c := s.CPU.Cores[j]
			label := fmt.Sprintf("C%d", c.ID)
			item := label + " " + gradientMeter(c.Percent, max(5, cellWidth-len(label)-1))
			b.WriteString(item)
			if j+1 < min(i+cols, len(s.CPU.Cores)) {
				b.WriteByte(' ')
			}
		}
		cores = append(cores, b.String())
	}
	return lipgloss.JoinHorizontal(lipgloss.Top, lipgloss.NewStyle().Width(left).Render(strings.Join(side, "\n")), " ", strings.Join(cores, "\n"))
}

func (m *Model) resourcesPanel(s system.Sample, width int) string {
	bar := max(8, width-25)
	lines := []string{
		fmt.Sprintf("Mem %s  %s/%s", gradientMeter(s.Memory.Percent, bar), formatBytes(float64(s.Memory.Used)), formatBytes(float64(s.Memory.Total))),
		fmt.Sprintf("Swap %s  %s/%s", gradientMeter(s.Memory.Swap.Percent, bar), formatBytes(float64(s.Memory.Swap.Used)), formatBytes(float64(s.Memory.Swap.Total))),
		fmt.Sprintf("Disco %s  %s/%s", gradientMeter(s.Disk.Percent, bar), formatBytes(float64(s.Disk.Used)), formatBytes(float64(s.Disk.Total))),
		fmt.Sprintf("Disco ↓ %s/s  ↑ %s/s", formatBytes(s.Disk.ReadBps), formatBytes(s.Disk.WriteBps)),
		fmt.Sprintf("Rede ↓ %s/s  ↑ %s/s", formatBytes(s.Network.RxBps), formatBytes(s.Network.TxBps)),
	}
	rx := m.series(func(s system.Sample) float64 { return s.Network.RxBps })
	tx := m.series(func(s system.Sample) float64 { return s.Network.TxBps })
	maximum := 0.0
	for _, v := range rx {
		maximum = math.Max(maximum, v)
	}
	for _, v := range tx {
		maximum = math.Max(maximum, v)
	}
	lines = append(lines, brailleChart(rx, max(1, width), 2, maximum, false), brailleChart(tx, max(1, width), 2, maximum, true))
	return strings.Join(lines, "\n")
}

func (m *Model) testPanel(s system.Sample, width int) string {
	var b strings.Builder
	if curr := m.state.Current; curr != nil && curr.Run != nil {
		r := curr.Run
		step := "Preparando execução"
		if current := r.CurrentStep(); current != nil {
			step = terminalText(current.Name)
		}
		spinner := []rune("⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏")
		i := int(s.At.Unix() % int64(len(spinner)))
		if i < 0 {
			i = 0
		}
		fmt.Fprintf(&b, "%s · %s · %s\n%c %s (%d/%d)\n%s  restante %s\n", terminalText(r.Requester), terminalText(r.Project), branchCommit(r.Branch, r.Commit), spinner[i], step, curr.StepIndex, curr.StepTotal, gradientMeter(float64(curr.Progress), max(8, width-18)), (time.Duration(curr.RemainingSec) * time.Second).String())
	} else {
		b.WriteString("Nenhum teste em execução.\n")
	}
	if s.K6.Active {
		fmt.Fprintf(&b, "%.1f req/s · %s %.1f ms · erros %.1f%% · %d VUs\n", s.K6.ReqPerSec, terminalText(s.K6.DurationMetric), s.K6.DurationMs, s.K6.FailurePercent, s.K6.VUs)
		b.WriteString(brailleChart(m.series(func(s system.Sample) float64 { return s.K6.ReqPerSec }), max(1, width), 3, 0, false))
	} else if m.state.Current != nil {
		b.WriteString("Aguardando métricas do k6.")
	}
	return strings.TrimSuffix(b.String(), "\n")
}

func (m *Model) containersPanel(s system.Sample, width int) string {
	if len(s.Containers) == 0 {
		return "Nenhum container acompanhado."
	}
	cs := append([]system.Container(nil), s.Containers...)
	sort.SliceStable(cs, func(i, j int) bool {
		x, y := cs[i], cs[j]
		if m.sortOrder == "cpu" && x.CPUPercent != y.CPUPercent {
			return x.CPUPercent > y.CPUPercent
		}
		if m.sortOrder == "memoria" && x.MemoryPercent != y.MemoryPercent {
			return x.MemoryPercent > y.MemoryPercent
		}
		return x.Name < y.Name
	})
	var b strings.Builder
	b.WriteString("NOME                 CPU        MEMÓRIA / LIMITE\n")
	for _, c := range cs {
		fmt.Fprintf(&b, "%-20s %5.1f%%     %s / %s\n", ansi.Truncate(terminalText(c.Name), 20, ""), c.CPUPercent, formatBytes(float64(c.MemoryUsed)), formatBytes(float64(c.MemoryLimit)))
	}
	return strings.TrimSuffix(b.String(), "\n")
}

func (m *Model) queuePanel() string {
	if len(m.state.Queue) == 0 {
		return "Nenhum teste na fila."
	}
	var b strings.Builder
	for _, item := range m.state.Queue {
		if item.Run != nil {
			r := item.Run
			wait := time.Since(r.CreatedAt).Round(time.Second)
			if wait < 0 {
				wait = 0
			}
			fmt.Fprintf(&b, "%d · %s · %s · %s · %s\n", item.Position, terminalText(r.Requester), terminalText(r.Project), branchCommit(r.Branch, r.Commit), wait)
		}
	}
	return strings.TrimSuffix(b.String(), "\n")
}

func branchCommit(branch, commit string) string {
	branch = terminalText(branch)
	if branch != "" && commit != "" {
		return branch + "@" + shortHash(commit)
	}
	return branch + shortHash(commit)
}

func (m *Model) versionPanel() string {
	v := m.info.Version
	if v == "" {
		v = "dev"
	}
	backup := "nenhum backup"
	if m.backup != nil {
		status := "falhou"
		if m.backup.OK {
			status = "ok"
		}
		backup = terminalText(m.backup.DoneAt) + " · " + status
	}
	return fmt.Sprintf("lab-carga %s · %s\nBackup: %s", terminalText(v), shortHash(m.info.Commit), backup)
}
