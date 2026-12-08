package system

import (
	"math"
	"testing"
)

func near(a, b float64) bool {
	return math.Abs(a-b) < 1e-9
}

func TestRate(t *testing.T) {
	if got := rate(1500, 1000, 2); !near(got, 250) {
		t.Errorf("rate(1500,1000,2) = %v, quer 250", got)
	}
	// Counter reset (interface restart) must not produce a negative spike.
	if got := rate(10, 1000, 1); got != 0 {
		t.Errorf("taxa com reset = %v, quer 0", got)
	}
	if got := rate(1500, 1000, 0); got != 0 {
		t.Errorf("taxa com dt zero = %v, quer 0", got)
	}
}

func TestUsage(t *testing.T) {
	// 100 units elapsed between readings; 50 of them idle: 50% busy.
	curr := cpuTime{total: 200, idle: 100}
	prev := cpuTime{total: 100, idle: 50}
	if got := usage(curr, prev); !near(got, 50) {
		t.Errorf("usage = %v, quer 50", got)
	}

	// Without previous reading, returns average since boot.
	if got := usage(cpuTime{total: 100, idle: 25}, cpuTime{}); !near(got, 75) {
		t.Errorf("ocupacao desde o boot = %v, quer 75", got)
	}

	// With no elapsed time, returns 0.
	if got := usage(prev, prev); got != 0 {
		t.Errorf("ocupacao sem dt = %v, quer 0", got)
	}
}
