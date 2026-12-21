package footprint

import (
	"sort"
	"time"
)

// This file splits the footprint the provider reports for a GPU instance
// type between the models that held its GPUs. The provider's figure is not
// changed: it is divided by how much of the GPU memory the scheduler (HAMi,
// or whole GPUs without it) gave each model, over time. The split is this
// project's, and the report says so; what no model held is reported as
// idle, never spread over the models.

// UnknownModel names a serving pod whose model could not be read.
const UnknownModel = "unknown"

// ShareKey is a model on an instance type in a zone. An empty Model is the
// capacity itself: the seconds GPU nodes of that type were up.
type ShareKey struct {
	InstanceType string `json:"instanceType"`
	Zone         string `json:"zone"`
	Model        string `json:"model"`
}

// ShareRow is GPU time on one UTC day: for a model, node-seconds weighted by
// the fraction of the node's GPU memory it held; for the capacity (empty
// Model), plain node-seconds.
type ShareRow struct {
	Day string `json:"day"`
	ShareKey
	Seconds float64 `json:"seconds"`
}

// GPUNode is a node with GPUs, as the cluster describes it.
type GPUNode struct {
	Name         string
	InstanceType string
	Zone         string
	// GPUMemMiB is the node's total GPU memory; GPUCount its GPUs.
	GPUMemMiB float64
	GPUCount  int
}

// ModelPod is a model server on a GPU node.
type ModelPod struct {
	Node  string
	Model string
	// GPUMemMiB is the GPU memory HAMi allocated to the pod, summed over
	// its devices; 0 without HAMi. GPUs is the whole GPUs it asked for,
	// used only when GPUMemMiB is unknown.
	GPUMemMiB float64
	GPUs      int
}

// Sample turns one observation of the cluster into the GPU time of the
// seconds since the previous one. Every GPU node adds capacity; every model
// adds its fraction of its node. Fractions on a node that add up to more
// than the node (overcommitted GPU memory) are scaled down to fit it.
func Sample(nodes []GPUNode, pods []ModelPod, seconds float64, at time.Time) []ShareRow {
	if seconds <= 0 {
		return nil
	}
	day := at.UTC().Format(DayLayout)
	byName := map[string]GPUNode{}
	sums := map[ShareKey]float64{}
	for _, n := range nodes {
		if n.InstanceType == "" {
			continue
		}
		byName[n.Name] = n
		sums[ShareKey{InstanceType: n.InstanceType, Zone: n.Zone}] += seconds
	}
	type held struct {
		model    string
		fraction float64
	}
	perNode := map[string][]held{}
	for _, p := range pods {
		n, ok := byName[p.Node]
		if !ok {
			continue
		}
		var f float64
		switch {
		case p.GPUMemMiB > 0 && n.GPUMemMiB > 0:
			f = p.GPUMemMiB / n.GPUMemMiB
		case p.GPUs > 0 && n.GPUCount > 0:
			f = float64(p.GPUs) / float64(n.GPUCount)
		}
		if f <= 0 {
			continue
		}
		model := p.Model
		if model == "" {
			model = UnknownModel
		}
		perNode[p.Node] = append(perNode[p.Node], held{model, f})
	}
	for name, hs := range perNode {
		n := byName[name]
		var total float64
		for _, h := range hs {
			total += h.fraction
		}
		scale := 1.0
		if total > 1 {
			scale = 1 / total
		}
		for _, h := range hs {
			sums[ShareKey{InstanceType: n.InstanceType, Zone: n.Zone, Model: h.model}] += seconds * h.fraction * scale
		}
	}
	out := make([]ShareRow, 0, len(sums))
	for k, s := range sums {
		out = append(out, ShareRow{Day: day, ShareKey: k, Seconds: s})
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i].ShareKey, out[j].ShareKey
		if a.InstanceType != b.InstanceType {
			return a.InstanceType < b.InstanceType
		}
		if a.Zone != b.Zone {
			return a.Zone < b.Zone
		}
		return a.Model < b.Model
	})
	return out
}

// ModelImpact is the part of the GPU footprint a model held.
type ModelImpact struct {
	Model string `json:"model"`
	Impact
	// GPUShare is the fraction (0..1) of the GPU capacity the model held
	// over the days that could be split.
	GPUShare float64 `json:"gpuShare"`
}

// ModelReport is the provider's GPU footprint split between models.
type ModelReport struct {
	// Total is what the provider reported for the GPU instance types the
	// cluster's GPU nodes run on. ByModel, Idle and Unattributed add up to
	// it.
	Total   Impact        `json:"total"`
	ByModel []ModelImpact `json:"byModel"`
	// Idle is GPU capacity no model held.
	Idle Impact `json:"idle"`
	// Unattributed is days the provider reported but for which no placement
	// was recorded (before this was deployed, or while it was down).
	Unattributed Impact `json:"unattributed"`
	// FirstDay is the first day with recorded placement ("" when none).
	FirstDay string `json:"firstDay"`
	// SKUs are the provider products that were split.
	SKUs []string `json:"skus"`
}

// Attribute splits the rows of GPU instance types between models. skuOf
// gives the provider's SKU for an instance type in a zone; rows of any other
// SKU are left out. shares may cover more days than rows: its first day is
// reported as the start of the placement history.
func Attribute(rows []Row, shares []ShareRow, skuOf func(instanceType, zone string) string) ModelReport {
	out := ModelReport{ByModel: []ModelImpact{}, SKUs: []string{}}
	type daySKU struct{ day, sku string }
	capacity := map[daySKU]float64{}
	models := map[daySKU]map[string]float64{}
	gpuSKU := map[string]bool{}
	for _, s := range shares {
		if out.FirstDay == "" || s.Day < out.FirstDay {
			out.FirstDay = s.Day
		}
		sku := skuOf(s.InstanceType, s.Zone)
		if sku == "" {
			continue
		}
		gpuSKU[sku] = true
		k := daySKU{s.Day, sku}
		if s.Model == "" {
			capacity[k] += s.Seconds
			continue
		}
		if models[k] == nil {
			models[k] = map[string]float64{}
		}
		models[k][s.Model] += s.Seconds
	}
	perModel := map[string]*ModelImpact{}
	seen := map[string]bool{}
	var heldSeconds = map[string]float64{}
	var capacitySeconds float64
	for _, r := range rows {
		if !gpuSKU[r.SKU] {
			continue
		}
		if !seen[r.SKU] {
			seen[r.SKU] = true
			out.SKUs = append(out.SKUs, r.SKU)
		}
		out.Total.add(r)
		k := daySKU{r.Day, r.SKU}
		capSec := capacity[k]
		if capSec <= 0 {
			out.Unattributed.add(r)
			continue
		}
		capacitySeconds += capSec
		left := 1.0
		for model, sec := range models[k] {
			f := sec / capSec
			if f > left {
				f = left
			}
			left -= f
			m, ok := perModel[model]
			if !ok {
				m = &ModelImpact{Model: model}
				perModel[model] = m
			}
			m.KgCO2e += r.KgCO2e * f
			m.M3Water += r.M3Water * f
			heldSeconds[model] += capSec * f
		}
		out.Idle.KgCO2e += r.KgCO2e * left
		out.Idle.M3Water += r.M3Water * left
	}
	for model, m := range perModel {
		if capacitySeconds > 0 {
			m.GPUShare = heldSeconds[model] / capacitySeconds
		}
		out.ByModel = append(out.ByModel, *m)
	}
	sort.Slice(out.ByModel, func(i, j int) bool {
		if out.ByModel[i].KgCO2e != out.ByModel[j].KgCO2e {
			return out.ByModel[i].KgCO2e > out.ByModel[j].KgCO2e
		}
		return out.ByModel[i].Model < out.ByModel[j].Model
	})
	sort.Strings(out.SKUs)
	return out
}
