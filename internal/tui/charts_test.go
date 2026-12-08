package tui

import (
	"math"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestBrailleChart(t *testing.T) {
	tests := []struct {
		name          string
		values        []float64
		width, height int
		maximum       float64
		mirrored      bool
		want          string
	}{
		{"vazio", nil, 2, 2, 100, false, "  \n  "},
		{"largura zero", []float64{100}, 0, 1, 100, false, ""},
		{"altura negativa", []float64{100}, 1, -1, 100, false, ""},
		{"alinhado à direita", []float64{100}, 2, 1, 100, false, " \u28b8"},
		{"janela deslizante", []float64{0, 100, 0, 100, 0}, 2, 1, 100, false, "\u2847\u2847"},
		{"duas linhas", []float64{50}, 1, 2, 100, false, " \n\u28b8"},
		{"espelhado", []float64{50}, 1, 2, 100, true, "\u28b8\n "},
		{"pontos inferiores", []float64{50}, 1, 1, 100, false, "\u28a0"},
		{"pontos superiores", []float64{50}, 1, 1, 100, true, "\u2818"},
		{"máximo inválido", []float64{100}, 1, 1, 0, false, " "},
		{"valor inválido", []float64{math.NaN()}, 1, 1, 100, false, " "},
		{"valor saturado", []float64{200}, 1, 1, 100, false, "\u28b8"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ansi.Strip(brailleChart(tt.values, tt.width, tt.height, tt.maximum, tt.mirrored))
			if got != tt.want {
				t.Errorf("obtido %q, esperado %q", got, tt.want)
			}
		})
	}
}

func TestGradientMeter(t *testing.T) {
	tests := []struct {
		value float64
		width int
		want  string
	}{
		{50, 9, "▮▮▯▯  50%"},
		{0, 9, "▯▯▯▯   0%"},
		{100, 9, "▮▮▮▮ 100%"},
		{150, 9, "▮▮▮▮ 100%"},
		{math.NaN(), 5, "   0%"},
		{100, 4, "100%"},
		{100, 2, "0%"},
		{50, 0, ""},
	}
	for _, tt := range tests {
		got := ansi.Strip(gradientMeter(tt.value, tt.width))
		if got != tt.want {
			t.Errorf("valor %v, largura %d: obtido %q, esperado %q", tt.value, tt.width, got, tt.want)
		}
	}
}

func TestGradientColors(t *testing.T) {
	if gradientColor(0) == gradientColor(0.5) || gradientColor(0.5) == gradientColor(1) || gradientColor(0) == gradientColor(1) {
		t.Fatal("o gradiente deve distinguir verde, amarelo e vermelho")
	}
}
