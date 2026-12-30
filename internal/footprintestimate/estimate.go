// Package footprintestimate estimates the carbon footprint of the cluster's
// AWS nodes per UTC day.
//
// It is the counterpart of internal/footprint, which only holds what a cloud
// provider reports. The two never share a table, a type or a total: an
// estimate must not be read as a provider's figure, or added to one.
//
// For each instance type and region:
//
//	manufacturing = node hours x hardware footprint per hour (Boavizta)
//	electricity   = node hours x power (kW) x PUE x grid intensity of the day
//	water         = node hours x power (kW) x WUE
//
// Water is what the data centre evaporates to cool the servers, as AWS
// publishes it per region. The water used to generate the electricity and to
// make the hardware is not in it.
package footprintestimate

import (
	"context"
	"sort"
	"time"
)

// DayLayout is how a UTC day is written everywhere in this package.
const DayLayout = "2006-01-02"

// Why node hours could not be estimated. They are kept and shown, so a low
// total is never mistaken for a low footprint.
const (
	ReasonNoType    = "unknown_instance_type" // Prometheus does not say what the node is
	ReasonNoProfile = "no_hardware_profile"   // Boavizta does not know the type
	ReasonNoGrid    = "no_daily_grid_data"    // no daily grid intensity for the region
	ReasonGridGap   = "grid_data_missing"     // the region has one, but not for that day
)

// Row is the estimate for one instance type in one region on one UTC day.
type Row struct {
	Day          string
	InstanceType string
	Region       string
	NodeHours    float64
	// Reason is empty when the row is estimated; the fields below are then
	// set. Otherwise only NodeHours is.
	Reason          string
	KgManufacturing float64
	KgElectricity   float64
	// KWh is the electricity of the servers, before the data centre's
	// overhead (PUE).
	KWh float64
	PUE float64
	// GridKgPerKWh is the day's average grid carbon intensity.
	GridKgPerKWh float64
	// MeasuredGPUHours are the node hours whose GPU power was measured
	// (DCGM) and AssumedLoadHours those whose CPU load was not known.
	MeasuredGPUHours float64
	AssumedLoadHours float64
	// Provisional: the grid intensity is the average of earlier days. Such
	// rows are never stored.
	Provisional bool
}

// Store keeps the rows. A day is always written whole.
type Store interface {
	ReplaceDay(day string, rows []Row) error
	// Rows returns the rows of the days from..to, both inclusive.
	Rows(from, to string) ([]Row, error)
	// Bounds returns the oldest and newest day held ("" when empty).
	Bounds() (first, last string, err error)
	Close() error
}

// Impact is an estimate and its two parts.
type Impact struct {
	KgCO2e          float64 `json:"kgCO2e"`
	KgManufacturing float64 `json:"kgManufacturing"`
	KgElectricity   float64 `json:"kgElectricity"`
	KWh             float64 `json:"kWh"`
	M3Water         float64 `json:"m3Water"`
	NodeHours       float64 `json:"nodeHours"`
}

func (i *Impact) add(r Row) {
	i.KgCO2e += r.KgManufacturing + r.KgElectricity
	i.KgManufacturing += r.KgManufacturing
	i.KgElectricity += r.KgElectricity
	i.KWh += r.KWh
	// Worked out here, not stored: it only needs the energy and the region.
	i.M3Water += r.KWh * awsRegions[r.Region].WUE / 1000
	i.NodeHours += r.NodeHours
}

// DayImpact is one day's estimate.
type DayImpact struct {
	Day string `json:"day"`
	// Provisional is set while the day's own grid intensity is not known: its
	// electricity is at the average of the last days that have one.
	Provisional bool `json:"provisional,omitempty"`
	Impact
}

// TypeImpact is the estimate of one instance type in one region.
type TypeImpact struct {
	InstanceType string `json:"instanceType"`
	Region       string `json:"region"`
	Impact
}

// Gap is node time left out of the estimate, and why.
type Gap struct {
	InstanceType string  `json:"instanceType"`
	Region       string  `json:"region"`
	Reason       string  `json:"reason"`
	NodeHours    float64 `json:"nodeHours"`
}

// GridImpact is one region's data centre overhead and average grid intensity
// over the estimated days.
type GridImpact struct {
	Region       string  `json:"region"`
	PUE          float64 `json:"pue"`
	WUE          float64 `json:"wue"` // litres per kWh of the servers
	GramsPerKWh  float64 `json:"gramsPerKWh"`
	weight, gsum float64
}

// Report is a period summed.
type Report struct {
	Totals         Impact       `json:"totals"`
	ByDay          []DayImpact  `json:"byDay"`
	ByInstanceType []TypeImpact `json:"byInstanceType"`
	Regions        []GridImpact `json:"regions"`
	// NotEstimated lists the node hours outside the totals.
	NotEstimated     []Gap   `json:"notEstimated"`
	MeasuredGPUHours float64 `json:"measuredGpuHours"`
	AssumedLoadHours float64 `json:"assumedLoadHours"`
}

// Build sums rows into a Report: days in order, types by carbon, largest
// first. The slices are never nil.
func Build(rows []Row) Report {
	type key struct{ a, b, c string }
	days := map[string]*DayImpact{}
	types := map[key]*TypeImpact{}
	gaps := map[key]*Gap{}
	regions := map[string]*GridImpact{}
	out := Report{ByDay: []DayImpact{}, ByInstanceType: []TypeImpact{}, Regions: []GridImpact{}, NotEstimated: []Gap{}}
	for _, r := range rows {
		if r.Reason != "" {
			k := key{r.InstanceType, r.Region, r.Reason}
			if gaps[k] == nil {
				gaps[k] = &Gap{InstanceType: r.InstanceType, Region: r.Region, Reason: r.Reason}
			}
			gaps[k].NodeHours += r.NodeHours
			continue
		}
		out.Totals.add(r)
		out.MeasuredGPUHours += r.MeasuredGPUHours
		out.AssumedLoadHours += r.AssumedLoadHours
		if days[r.Day] == nil {
			days[r.Day] = &DayImpact{Day: r.Day, Provisional: r.Provisional}
		}
		days[r.Day].add(r)
		k := key{r.InstanceType, r.Region, ""}
		if types[k] == nil {
			types[k] = &TypeImpact{InstanceType: r.InstanceType, Region: r.Region}
		}
		types[k].add(r)
		if regions[r.Region] == nil {
			regions[r.Region] = &GridImpact{Region: r.Region, WUE: awsRegions[r.Region].WUE}
		}
		// Weighted by the electricity used, so the figure explains the
		// total. Rows are in day order: the latest PUE wins.
		g := regions[r.Region]
		g.PUE = r.PUE
		g.weight += r.KWh
		g.gsum += r.KWh * r.GridKgPerKWh * 1000
	}
	for _, d := range days {
		out.ByDay = append(out.ByDay, *d)
	}
	sort.Slice(out.ByDay, func(i, j int) bool { return out.ByDay[i].Day < out.ByDay[j].Day })
	for _, t := range types {
		out.ByInstanceType = append(out.ByInstanceType, *t)
	}
	sort.Slice(out.ByInstanceType, func(i, j int) bool {
		a, b := out.ByInstanceType[i], out.ByInstanceType[j]
		if a.KgCO2e != b.KgCO2e {
			return a.KgCO2e > b.KgCO2e
		}
		return a.InstanceType+a.Region < b.InstanceType+b.Region
	})
	for _, g := range regions {
		if g.weight > 0 {
			g.GramsPerKWh = g.gsum / g.weight
		}
		out.Regions = append(out.Regions, *g)
	}
	sort.Slice(out.Regions, func(i, j int) bool { return out.Regions[i].Region < out.Regions[j].Region })
	for _, g := range gaps {
		out.NotEstimated = append(out.NotEstimated, *g)
	}
	sort.Slice(out.NotEstimated, func(i, j int) bool {
		a, b := out.NotEstimated[i], out.NotEstimated[j]
		if a.NodeHours != b.NodeHours {
			return a.NodeHours > b.NodeHours
		}
		return a.InstanceType+a.Region+a.Reason < b.InstanceType+b.Region+b.Reason
	})
	return out
}

// NodeSource says which nodes ran on a UTC day, for how long and how busy.
type NodeSource interface {
	// Day returns ok=false when the day is not held from its start, so a
	// partial day is never stored as a whole one.
	Day(ctx context.Context, day time.Time) (nodes []NodeDay, ok bool, err error)
}

// NodeDay is one node on one UTC day.
type NodeDay struct {
	Name         string
	InstanceType string // "" when unknown
	Region       string
	Hours        float64
	// CPULoad is the average CPU use, 0..1; nil when not measured.
	CPULoad *float64
	// GPUWatts is the measured draw of all its GPUs together; nil when not
	// measured.
	GPUWatts *float64
}

// HardwareSource knows the footprint of an instance type.
type HardwareSource interface {
	// Profile returns ok=false when the type is not known.
	Profile(ctx context.Context, instanceType string, cpuLoadPct int) (p Profile, ok bool, err error)
}

// Profile is one instance at one CPU load.
type Profile struct {
	// KgPerHour is manufacturing, spread over the hardware's lifetime.
	KgPerHour float64
	// Watts is the whole instance, GPUs included; GPUWatts the GPUs' part.
	Watts    float64
	GPUWatts float64
}

// GridSource knows the daily carbon intensity of a country's grid.
type GridSource interface {
	// Day returns the average kg CO2e per kWh of one UTC day. ok is false
	// when it is not published yet.
	Day(ctx context.Context, country string, day time.Time) (kgPerKWh float64, ok bool, err error)
}

// defaultLoadPct is the CPU load assumed when it was not measured: the same
// default Boavizta uses.
const defaultLoadPct = 50

// gridWait is how long a day's grid data is waited for. After it the day is
// stored without the regions concerned, which are reported as left out:
// dropping the day would lower the total without a sign of it.
const gridWait = 3 * 24 * time.Hour

// Estimator computes one day.
type Estimator struct {
	Nodes    NodeSource
	Hardware HardwareSource
	Grid     GridSource
	Now      func() time.Time
}

// Day estimates one UTC day. ok is false when an input is not there yet (the
// day's nodes, or its grid intensity within gridWait): nothing should be
// stored.
func (e *Estimator) Day(ctx context.Context, day time.Time) (rows []Row, ok bool, err error) {
	nodes, ok, err := e.Nodes.Day(ctx, day)
	if err != nil || !ok {
		return nil, false, err
	}
	type key struct{ instanceType, region string }
	sums := map[key]*Row{}
	now := time.Now
	if e.Now != nil {
		now = e.Now
	}
	grid := map[string]float64{} // by country; negative: missing for good
	for _, n := range nodes {
		if n.Hours <= 0 {
			continue
		}
		region, isAWS := awsRegions[n.Region]
		if n.Region != "" && !isAWS {
			continue // not an AWS node
		}
		k := key{n.InstanceType, n.Region}
		r := sums[k]
		if r == nil {
			r = &Row{Day: day.UTC().Format(DayLayout), InstanceType: n.InstanceType, Region: n.Region}
			sums[k] = r
		}
		r.NodeHours += n.Hours
		if r.Reason != "" {
			continue
		}
		switch {
		case n.InstanceType == "" || n.Region == "":
			r.Reason = ReasonNoType
			continue
		case region.Country == "":
			r.Reason = ReasonNoGrid
			continue
		}
		load := defaultLoadPct
		if n.CPULoad != nil {
			load = clampPct(*n.CPULoad * 100)
		}
		p, known, err := e.Hardware.Profile(ctx, n.InstanceType, load)
		if err != nil {
			return nil, false, err
		}
		if !known {
			r.Reason = ReasonNoProfile
			continue
		}
		intensity, have := grid[region.Country]
		if !have {
			var published bool
			if intensity, published, err = e.Grid.Day(ctx, region.Country, day); err != nil {
				return nil, false, err
			}
			if !published {
				if now().Sub(day.UTC().Truncate(24*time.Hour).Add(24*time.Hour)) < gridWait {
					return nil, false, nil
				}
				intensity = -1
			}
			grid[region.Country] = intensity
		}
		if intensity < 0 {
			r.Reason = ReasonGridGap
			continue
		}
		watts := p.Watts
		if n.GPUWatts != nil {
			watts = p.Watts - p.GPUWatts + *n.GPUWatts
			r.MeasuredGPUHours += n.Hours
		}
		if n.CPULoad == nil {
			r.AssumedLoadHours += n.Hours
		}
		kwh := n.Hours * watts / 1000
		r.KWh += kwh
		r.PUE, r.GridKgPerKWh = region.PUE, intensity
		r.KgManufacturing += n.Hours * p.KgPerHour
		r.KgElectricity += kwh * region.PUE * intensity
	}
	rows = make([]Row, 0, len(sums))
	for _, r := range sums {
		rows = append(rows, *r)
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].InstanceType != rows[j].InstanceType {
			return rows[i].InstanceType < rows[j].InstanceType
		}
		return rows[i].Region < rows[j].Region
	})
	return rows, true, nil
}

func clampPct(v float64) int {
	switch {
	case v < 0:
		return 0
	case v > 100:
		return 100
	}
	return int(v + 0.5)
}
