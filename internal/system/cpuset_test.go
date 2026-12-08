package system

import (
	"reflect"
	"testing"
)

func TestParseCPUset(t *testing.T) {
	cases := []struct {
		input string
		want  []int
		err   bool
	}{
		{"", nil, false},
		{"  ", nil, false},
		{"0", []int{0}, false},
		{"0-3", []int{0, 1, 2, 3}, false},
		{"0,2-4,7", []int{0, 2, 3, 4, 7}, false},
		{"7,2-4,0,3", []int{0, 2, 3, 4, 7}, false},
		{"1-2,2-3", []int{1, 2, 3}, false},
		{" 0 - 1 , 3 ", []int{0, 1, 3}, false},
		{"4-2", nil, true},
		{"a", nil, true},
		{"1,,2", nil, true},
		{"-1", nil, true},
	}
	for _, c := range cases {
		got, err := parseCPUset(c.input)
		if c.err {
			if err == nil {
				t.Errorf("parseCPUset(%q): esperava erro, veio %v", c.input, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("parseCPUset(%q): erro inesperado: %v", c.input, err)
			continue
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("parseCPUset(%q) = %v, quer %v", c.input, got, c.want)
		}
	}
}

func TestGroupAverage(t *testing.T) {
	byID := map[int]float64{0: 10, 1: 30, 2: 50}

	g := groupAverage([]int{0, 1}, byID)
	if g.Average != 20 || !reflect.DeepEqual(g.Cores, []int{0, 1}) {
		t.Errorf("média de 0,1 = %+v, quer média 20", g)
	}

	// Offline core (absent from reading) is excluded from average without zeroing the group.
	g = groupAverage([]int{2, 9}, byID)
	if g.Average != 50 {
		t.Errorf("média com núcleo ausente = %v, quer 50", g.Average)
	}

	// Empty group: non-nil Cores (serializes as []) and zero average.
	g = groupAverage(nil, byID)
	if g.Cores == nil || len(g.Cores) != 0 || g.Average != 0 {
		t.Errorf("grupo vazio = %+v", g)
	}
}
