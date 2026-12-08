package system

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// cpuGroups holds the cores reserved for each role in the lab.
type cpuGroups struct {
	system    []int
	target    []int
	generator []int
}

// parseCPUset parses Docker cpuset notation ("0,2-4,7") and returns cores in
// ascending order without duplicates. Empty string returns an empty slice, not an error.
func parseCPUset(s string) ([]int, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, nil
	}
	seen := map[int]bool{}
	var cpus []int
	for _, part := range strings.Split(s, ",") {
		startStr, endStr, isRange := strings.Cut(strings.TrimSpace(part), "-")
		a, err := strconv.Atoi(strings.TrimSpace(startStr))
		if err != nil || a < 0 {
			return nil, fmt.Errorf("cpuset %q: trecho inválido %q", s, part)
		}
		b := a
		if isRange {
			b, err = strconv.Atoi(strings.TrimSpace(endStr))
			if err != nil || b < a {
				return nil, fmt.Errorf("cpuset %q: intervalo inválido %q", s, part)
			}
		}
		for n := a; n <= b; n++ {
			if !seen[n] {
				seen[n] = true
				cpus = append(cpus, n)
			}
		}
	}
	sort.Ints(cpus)
	return cpus, nil
}

// RemainingCPUs returns the cores that do not belong to any of the provided sets.
func RemainingCPUs(total int, sets ...string) string {
	used := make(map[int]bool)
	for _, set := range sets {
		cpus, err := parseCPUset(set)
		if err != nil {
			continue // the monitor records invalid configuration separately
		}
		for _, cpu := range cpus {
			used[cpu] = true
		}
	}
	var free []string
	for i := range total {
		if !used[i] {
			free = append(free, strconv.Itoa(i))
		}
	}
	return strings.Join(free, ",")
}

// groupAverage computes the mean across group cores present in the reading.
// Configured but absent (offline) cores do not pull the average toward zero.
func groupAverage(cpus []int, byID map[int]float64) Group {
	g := Group{Cores: append([]int{}, cpus...)}
	sum, n := 0.0, 0
	for _, id := range cpus {
		if p, ok := byID[id]; ok {
			sum += p
			n++
		}
	}
	if n > 0 {
		g.Average = sum / float64(n)
	}
	return g
}
