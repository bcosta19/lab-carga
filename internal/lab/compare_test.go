package lab

import "testing"

func comparisonReport(scenario string, vus int, p95 float64, endpoints ...*EndpointReport) *Report {
	return &Report{Scenarios: []*ScenarioReport{{Name: scenario, Levels: []*LevelReport{{VUs: vus, P95: p95, Endpoints: endpoints}}}}}
}

func TestCompareVersionsAndNoise(t *testing.T) {
	base := comparisonReport("busca", 10, 100, &EndpointReport{Name: "/a", P95: 200})
	other := comparisonReport("busca", 10, 80, &EndpointReport{Name: "/a", P95: 150}, &EndpointReport{Name: "/b", P95: 30})
	withoutLevel := comparisonReport("busca", 20, 60)
	repetition := comparisonReport("busca", 10, 115, &EndpointReport{Name: "/a", P95: 180})
	c := Compare([]*Run{{ID: "base"}, {ID: "outra"}, {ID: "terceira"}}, []*Report{base, other, withoutLevel}, []*Report{repetition})
	if len(c.Scenarios) != 1 || len(c.Scenarios[0].Rows) != 2 {
		t.Fatalf("cenários = %#v", c.Scenarios)
	}
	row := c.Scenarios[0].Rows[0]
	if len(row.Versions) != 3 || row.Versions[2] != nil || !row.NoiseMeasured || row.Noise != 15 {
		t.Errorf("linha = %#v", row)
	}
	if c.Scenarios[0].Rows[1].NoiseMeasured || c.Scenarios[0].Rows[1].Noise != 10 {
		t.Error("nível sem referência deve usar ruído padrão")
	}
	ep := c.Scenarios[0].Endpoints[0].Levels[0]
	if !ep.NoiseMeasured || ep.Noise != 10 || *ep.Versions[0] != 200 || *ep.Versions[1] != 150 || ep.Versions[2] != nil {
		t.Errorf("endpoint = %#v", ep)
	}
	if c.Scenarios[0].Endpoints[1].Levels[0].Versions[0] != nil {
		t.Error("endpoint ausente da referência deve ficar vazio")
	}
}

func TestNoiseBand(t *testing.T) {
	for _, tc := range []struct {
		base     float64
		values   []float64
		band     float64
		measured bool
	}{
		{100, nil, 10, false}, {0, []float64{1}, 10, false},
		{100, []float64{95, 120, 90}, 20, true}, {100, []float64{100}, 0, true},
	} {
		band, measured := noiseBand(tc.base, tc.values)
		if band != tc.band || measured != tc.measured {
			t.Errorf("noiseBand(%v, %v) = %v, %v", tc.base, tc.values, band, measured)
		}
	}
}
