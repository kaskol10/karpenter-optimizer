// Package footprint keeps the environmental footprint a cloud provider
// reports for an account: carbon emissions and water use per UTC day and
// product.
//
// Nothing here is estimated by this project. The figures are read from the
// provider as they are, with the provider's own method and limits, and a
// provider that reports none leaves the feature off.
package footprint

import (
	"context"
	"sort"
	"time"
)

// DayLayout is how a UTC day is written everywhere in this package.
const DayLayout = "2006-01-02"

// Row is what the provider reports for one product on one UTC day.
type Row struct {
	Day string `json:"day"`
	// Project is the provider's project (or account) ID.
	Project string `json:"project"`
	// Locality is the zone when the provider reports one, the region
	// otherwise.
	Locality string `json:"locality"`
	// SKU is the provider's product identifier, e.g. an instance type in a
	// zone. Category is the provider's product family ("instances",
	// "block_storage", ...).
	SKU      string `json:"sku"`
	Category string `json:"category"`
	// KgCO2e is kilograms of CO2 equivalent; M3Water is cubic metres.
	KgCO2e  float64 `json:"kgCO2e"`
	M3Water float64 `json:"m3Water"`
}

// Provider reads the footprint a cloud provider reports.
type Provider interface {
	// Name identifies the provider ("scaleway").
	Name() string
	// InstanceSKU is the SKU the provider reports an instance type in a
	// zone under, so a cluster's GPU nodes can be matched to their rows.
	// "" when the provider has no such SKU.
	InstanceSKU(instanceType, zone string) string
	// Day returns the rows of one UTC day. ok is false when the provider has
	// not published that day yet: nothing is stored and the day is asked for
	// again later.
	Day(ctx context.Context, day time.Time) (rows []Row, ok bool, err error)
}

// Store keeps the rows. A day is always written whole, so a provider's
// revised figures replace the earlier ones.
type Store interface {
	ReplaceDay(day string, rows []Row) error
	// Rows returns the rows of the days from..to, both inclusive.
	Rows(from, to string) ([]Row, error)
	// Bounds returns the oldest and newest day held ("" when empty).
	Bounds() (first, last string, err error)
	// AddShares adds GPU time to its day, instance type, zone and model.
	AddShares(rows []ShareRow) error
	// Shares returns the GPU time of the days from..to, both inclusive, and
	// the first day any is held for ("" when none).
	Shares(from, to string) (rows []ShareRow, firstDay string, err error)
	Close() error
}

// Impact is a pair of totals.
type Impact struct {
	KgCO2e  float64 `json:"kgCO2e"`
	M3Water float64 `json:"m3Water"`
}

func (i *Impact) add(r Row) {
	i.KgCO2e += r.KgCO2e
	i.M3Water += r.M3Water
}

// DayImpact is one day's total.
type DayImpact struct {
	Day string `json:"day"`
	Impact
}

// GroupImpact is the total of one category or SKU.
type GroupImpact struct {
	Name string `json:"name"`
	// Category is set on SKU groups.
	Category string `json:"category,omitempty"`
	Impact
}

// Report is a period summed three ways.
type Report struct {
	Totals     Impact        `json:"totals"`
	ByDay      []DayImpact   `json:"byDay"`
	ByCategory []GroupImpact `json:"byCategory"`
	BySKU      []GroupImpact `json:"bySku"`
}

// Build sums rows into a Report: days in order, groups by carbon, largest
// first. The slices are never nil.
func Build(rows []Row) Report {
	out := Report{ByDay: []DayImpact{}, ByCategory: []GroupImpact{}, BySKU: []GroupImpact{}}
	days := map[string]*DayImpact{}
	cats := map[string]*GroupImpact{}
	skus := map[string]*GroupImpact{}
	for _, r := range rows {
		out.Totals.add(r)
		d, ok := days[r.Day]
		if !ok {
			d = &DayImpact{Day: r.Day}
			days[r.Day] = d
		}
		d.add(r)
		c, ok := cats[r.Category]
		if !ok {
			c = &GroupImpact{Name: r.Category}
			cats[r.Category] = c
		}
		c.add(r)
		s, ok := skus[r.SKU]
		if !ok {
			s = &GroupImpact{Name: r.SKU, Category: r.Category}
			skus[r.SKU] = s
		}
		s.add(r)
	}
	for _, d := range days {
		out.ByDay = append(out.ByDay, *d)
	}
	sort.Slice(out.ByDay, func(i, j int) bool { return out.ByDay[i].Day < out.ByDay[j].Day })
	out.ByCategory = ranked(cats)
	out.BySKU = ranked(skus)
	return out
}

func ranked(groups map[string]*GroupImpact) []GroupImpact {
	out := make([]GroupImpact, 0, len(groups))
	for _, g := range groups {
		out = append(out, *g)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].KgCO2e != out[j].KgCO2e {
			return out[i].KgCO2e > out[j].KgCO2e
		}
		return out[i].Name < out[j].Name
	})
	return out
}
