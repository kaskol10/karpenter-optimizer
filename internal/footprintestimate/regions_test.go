package footprintestimate

import (
	"math"
	"testing"
)

func TestEveryEstimatedRegionHasAWaterFigure(t *testing.T) {
	t.Parallel()
	for name, r := range awsRegions {
		if (r.Country != "") != (r.WUE > 0) {
			t.Errorf("%s: country %q but WUE %v", name, r.Country, r.WUE)
		}
	}
}

func TestWaterIsServerEnergyTimesWUE(t *testing.T) {
	t.Parallel()
	got := Build([]Row{
		{Day: "2026-03-01", InstanceType: "m5.large", Region: "eu-central-1", NodeHours: 24, KWh: 10, PUE: 1.24},
		{Day: "2026-03-01", InstanceType: "m5.large", Region: "eu-west-1", NodeHours: 24, KWh: 100, PUE: 1.1},
	})
	// 10 kWh x 0.17 L + 100 kWh x 0.02 L, with no PUE: AWS counts litres per
	// kWh of the servers.
	if math.Abs(got.Totals.M3Water-0.0037) > 1e-12 || got.ByDay[0].M3Water != got.Totals.M3Water {
		t.Errorf("water = %v m3, want 0.0037", got.Totals.M3Water)
	}
	if got.Regions[0].WUE != 0.17 || got.Regions[1].WUE != 0.02 {
		t.Errorf("regions = %+v", got.Regions)
	}
}
