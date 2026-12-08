package lab

import (
	"math"
	"sort"
)

type Comparison struct {
	Runs      []*Run                `json:"execucoes"`
	Reports   []*Report             `json:"relatorios"`
	Scenarios []*ScenarioComparison `json:"cenarios"`
}

type ScenarioComparison struct {
	Name      string               `json:"nome"`
	Rows      []ComparisonRow      `json:"linhas"`
	Endpoints []EndpointComparison `json:"endpoints"`
}

type ComparisonRow struct {
	VUs           int            `json:"vus"`
	Versions      []*LevelReport `json:"versoes"`
	Noise         float64        `json:"ruido"`
	NoiseMeasured bool           `json:"ruido_medido"`
}

type EndpointComparison struct {
	Name   string                    `json:"nome"`
	Levels []EndpointLevelComparison `json:"niveis"`
}

type EndpointLevelComparison struct {
	VUs           int        `json:"vus"`
	Versions      []*float64 `json:"versoes"`
	Noise         float64    `json:"ruido"`
	NoiseMeasured bool       `json:"ruido_medido"`
}

// Compare preserves the order of versions: the first is always the baseline.
// Repetitions must match the condition and commit of the baseline.
func Compare(runs []*Run, reports, repetitions []*Report) *Comparison {
	c := &Comparison{Runs: runs, Reports: reports}
	names := map[string]bool{}
	for _, r := range reports {
		for _, scenario := range r.Scenarios {
			names[scenario.Name] = true
		}
	}
	var scenarios []string
	for name := range names {
		scenarios = append(scenarios, name)
	}
	sort.Strings(scenarios)
	for _, name := range scenarios {
		cc := &ScenarioComparison{Name: name}
		levels := map[int]bool{}
		endpoints := map[string]bool{}
		for _, r := range reports {
			if scenario := findScenario(r, name); scenario != nil {
				for _, level := range scenario.Levels {
					levels[level.VUs] = true
					for _, ep := range level.Endpoints {
						endpoints[ep.Name] = true
					}
				}
			}
		}
		var vus []int
		for v := range levels {
			vus = append(vus, v)
		}
		sort.Ints(vus)
		for _, v := range vus {
			row := ComparisonRow{VUs: v, Versions: make([]*LevelReport, len(reports)), Noise: 10}
			for i, r := range reports {
				row.Versions[i] = findLevel(r, name, v)
			}
			if row.Versions[0] != nil {
				var values []float64
				for _, r := range repetitions {
					if n := findLevel(r, name, v); n != nil {
						values = append(values, n.P95)
					}
				}
				row.Noise, row.NoiseMeasured = noiseBand(row.Versions[0].P95, values)
			}
			cc.Rows = append(cc.Rows, row)
		}
		var eps []string
		for ep := range endpoints {
			eps = append(eps, ep)
		}
		sort.Strings(eps)
		for _, ep := range eps {
			ce := EndpointComparison{Name: ep}
			for _, row := range cc.Rows {
				cel := EndpointLevelComparison{VUs: row.VUs, Versions: make([]*float64, len(reports)), Noise: 10}
				for i, level := range row.Versions {
					if level != nil {
						if e := findEndpoint(level.Endpoints, ep); e != nil {
							cel.Versions[i] = &e.P95
						}
					}
				}
				if cel.Versions[0] != nil {
					var values []float64
					for _, r := range repetitions {
						if n := findLevel(r, name, row.VUs); n != nil {
							if e := findEndpoint(n.Endpoints, ep); e != nil {
								values = append(values, e.P95)
							}
						}
					}
					cel.Noise, cel.NoiseMeasured = noiseBand(*cel.Versions[0], values)
				}
				ce.Levels = append(ce.Levels, cel)
			}
			cc.Endpoints = append(cc.Endpoints, ce)
		}
		c.Scenarios = append(c.Scenarios, cc)
	}
	return c
}

func noiseBand(base float64, repetitions []float64) (float64, bool) {
	if base <= 0 || len(repetitions) == 0 {
		return 10, false
	}
	var highest float64
	for _, value := range repetitions {
		highest = math.Max(highest, math.Abs((value-base)/base)*100)
	}
	return highest, true
}

func findScenario(r *Report, name string) *ScenarioReport {
	for _, c := range r.Scenarios {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func findLevel(r *Report, name string, vus int) *LevelReport {
	if c := findScenario(r, name); c != nil {
		for _, n := range c.Levels {
			if n.VUs == vus {
				return n
			}
		}
	}
	return nil
}

func findEndpoint(eps []*EndpointReport, name string) *EndpointReport {
	for _, e := range eps {
		if e.Name == name {
			return e
		}
	}
	return nil
}
