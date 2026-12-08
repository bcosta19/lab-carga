package tui

import (
	"fmt"
	"math"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// brailleChart draws the most recent samples from left to right.
// Each cell represents two samples and four vertical levels; in mirrored mode,
// bars grow downward from the top instead of upward from the bottom.
func brailleChart(values []float64, width, height int, maximum float64, mirrored bool) string {
	if width <= 0 || height <= 0 {
		return ""
	}

	capacity := width * 2
	if len(values) > capacity {
		values = values[len(values)-capacity:]
	}
	start := capacity - len(values)
	levels := height * 4
	dots := [2][4]rune{{1, 2, 4, 64}, {8, 16, 32, 128}}
	var result strings.Builder
	for row := range height {
		if row > 0 {
			result.WriteByte('\n')
		}
		var content strings.Builder
		for col := range width {
			var mask rune
			for x := range 2 {
				idx := col*2 + x - start
				if idx < 0 || idx >= len(values) {
					continue
				}
				fraction := clampedFraction(values[idx], maximum)
				filled := int(math.Round(fraction * float64(levels)))
				for y := range 4 {
					pos := row*4 + y
					if (!mirrored && pos >= levels-filled) || (mirrored && pos < filled) {
						mask |= dots[x][y]
					}
				}
			}
			if mask == 0 {
				content.WriteByte(' ')
			} else {
				content.WriteRune('\u2800' + mask)
			}
		}
		// The gradient follows the distance from the bar base even when mirrored.
		pos := height - 1 - row
		if mirrored {
			pos = row
		}
		fraction := (float64(pos) + 0.5) / float64(height)
		result.WriteString(lipgloss.NewStyle().Foreground(gradientColor(fraction)).Render(content.String()))
	}
	return result.String()
}

// gradientMeter reserves width total cells, including the percentage label.
func gradientMeter(value float64, width int) string {
	if width <= 0 {
		return ""
	}
	fraction := clampedFraction(value, 100)
	percent := fmt.Sprintf("%3.0f%%", fraction*100)
	if width <= len(percent) {
		return percent[len(percent)-width:]
	}
	barWidth := width - len(percent) - 1
	filled := int(math.Round(fraction * float64(barWidth)))
	var result strings.Builder
	for i := range barWidth {
		if i < filled {
			color := gradientColor((float64(i) + 0.5) / float64(barWidth))
			result.WriteString(lipgloss.NewStyle().Foreground(color).Render("▮"))
		} else {
			result.WriteRune('▯')
		}
	}
	result.WriteByte(' ')
	result.WriteString(percent)
	return result.String()
}

func clampedFraction(value, maximum float64) float64 {
	if math.IsNaN(value) || math.IsNaN(maximum) || maximum <= 0 || value <= 0 {
		return 0
	}
	if value >= maximum {
		return 1
	}
	return value / maximum
}

func gradientColor(fraction float64) lipgloss.Color {
	switch {
	case fraction < 1.0/3:
		return lipgloss.Color("#50fa7b")
	case fraction < 2.0/3:
		return lipgloss.Color("#f1fa8c")
	default:
		return lipgloss.Color("#ff5555")
	}
}
