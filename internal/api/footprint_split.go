package api

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/karpenter-optimizer/internal/footprintestimate"
)

// carbonDays is how far back the average of an instance type goes.
const carbonDays = 30

// CarbonSplit is an estimated amount of CO2e for a month, by what it is for.
// The parts mean the same as in CostSplit.
type CarbonSplit struct {
	KgPerMonth           float64 `json:"kgPerMonth"`
	UsedKgPerMonth       float64 `json:"usedKgPerMonth"`
	IdleKgPerMonth       float64 `json:"idleKgPerMonth"`
	GPUIdleKgPerMonth    float64 `json:"gpuIdleKgPerMonth"`
	UnmeasuredKgPerMonth float64 `json:"unmeasuredKgPerMonth"`
}

// WorkloadCarbon is the part of its nodes' footprint a workload holds.
type WorkloadCarbon struct {
	CarbonSplit
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Type      string `json:"type,omitempty"`
	Pods      int    `json:"pods"`
}

// CarbonReport is the estimated footprint of the nodes that run now, for a
// month, split among their workloads the way /costs splits their price.
// KgPerMonth = the workloads + FreeKgPerMonth + UnsplitKgPerMonth.
type CarbonReport struct {
	// Enabled is false when the estimate is not configured.
	Enabled bool `json:"enabled"`
	CarbonSplit
	FreeKgPerMonth    float64 `json:"freeKgPerMonth"`
	UnsplitKgPerMonth float64 `json:"unsplitKgPerMonth"` // nodes of unknown size
	Nodes             int     `json:"nodes"`
	// NotEstimated is how many of the nodes have no estimate, because no day
	// of their instance type was estimated. They are not in the totals.
	NotEstimated int `json:"notEstimated"`
	// FirstDay and LastDay are the estimated days behind the averages.
	FirstDay    string           `json:"firstDay"`
	LastDay     string           `json:"lastDay"`
	UsageWindow string           `json:"usageWindow,omitempty"`
	Workloads   []WorkloadCarbon `json:"workloads"` // largest first
	CheckedAt   string           `json:"checkedAt"`
}

// getFootprintWorkloads godoc
// @Summary      Which workloads the estimated footprint is for
// @Description  An ESTIMATE, like /footprint/estimate: kilograms of CO2e of the AWS nodes that run now, for a month at the current size, split by workload into used, requested and not used, GPUs held while they did nothing, and not measured, with the free room on nodes. Each node counts for the average per hour of its instance type and region over the estimated days of the last 30, and is split like its price in /costs. Off (enabled=false) unless the estimate is configured.
// @Tags         footprint
// @Produce      json
// @Success      200  {object}  CarbonReport
// @Failure      500  {object}  map[string]interface{}
// @Failure      503  {object}  map[string]interface{}  "Kubernetes client not configured"
// @Router       /footprint/workloads [get]
func (s *Server) getFootprintWorkloads(c *gin.Context) {
	if s.footprintEstimate == nil || s.footprintEstimate.store == nil {
		c.JSON(200, CarbonReport{Workloads: []WorkloadCarbon{}})
		return
	}
	if s.k8sClient == nil {
		c.JSON(503, gin.H{"error": "Kubernetes client not configured"})
		return
	}
	s.awaitUsage(c.Request.Context())
	report, err := s.costReport(c.Request.Context())
	if err == nil {
		err = report.carbonErr
	}
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	c.JSON(200, report.carbon)
}

// carbonReport is nil when the estimate is not configured.
func (s *Server) carbonReport(nodes []TopologyNode, now time.Time) (*CarbonReport, error) {
	st := s.footprintEstimate
	if st == nil || st.store == nil {
		return nil, nil
	}
	day := now.UTC()
	rows, err := st.store.Rows(day.AddDate(0, 0, -carbonDays).Format(footprintestimate.DayLayout), day.Format(footprintestimate.DayLayout))
	if err != nil {
		return nil, fmt.Errorf("read the estimated footprint: %w", err)
	}
	return buildCarbon(nodes, rows), nil
}

type carbonKey struct{ instanceType, region string }

// buildCarbon splits kilograms with buildCosts, so that a workload gets the
// same part of a node's footprint as of its price.
func buildCarbon(nodes []TopologyNode, rows []footprintestimate.Row) *CarbonReport {
	type sum struct{ kg, hours float64 }
	sums := map[carbonKey]sum{}
	out := &CarbonReport{Enabled: true, Nodes: len(nodes), Workloads: []WorkloadCarbon{}}
	for _, r := range rows {
		if r.Reason != "" || r.NodeHours <= 0 {
			continue
		}
		k := carbonKey{r.InstanceType, r.Region}
		sums[k] = sum{sums[k].kg + r.KgManufacturing + r.KgElectricity, sums[k].hours + r.NodeHours}
		if out.FirstDay == "" || r.Day < out.FirstDay {
			out.FirstDay = r.Day
		}
		out.LastDay = max(out.LastDay, r.Day)
	}
	weighed := make([]TopologyNode, len(nodes))
	for i, n := range nodes {
		n.CostPerHour = nil
		// "eu-west-1a" is in "eu-west-1".
		region := strings.TrimRight(n.Zone, "abcdefghijklmnopqrstuvwxyz")
		if s, ok := sums[carbonKey{n.InstanceType, region}]; ok && region != "" {
			perHour := s.kg / s.hours
			n.CostPerHour = &perHour
		}
		weighed[i] = n
	}
	kg := buildCosts(weighed, nil)
	out.CarbonSplit = carbonOf(kg.CostSplit)
	out.FreeKgPerMonth, out.UnsplitKgPerMonth, out.NotEstimated = kg.FreePerMonth, kg.UnsplitPerMonth, kg.UnpricedNodes
	for _, ns := range kg.Namespaces {
		for _, w := range ns.Workloads {
			if w.CostPerMonth > 0 {
				out.Workloads = append(out.Workloads, WorkloadCarbon{CarbonSplit: carbonOf(w.CostSplit), Namespace: ns.Name, Name: w.Name, Type: w.Type, Pods: w.Pods})
			}
		}
	}
	sort.SliceStable(out.Workloads, func(i, j int) bool { return out.Workloads[i].KgPerMonth > out.Workloads[j].KgPerMonth })
	return out
}

func carbonOf(c CostSplit) CarbonSplit {
	return CarbonSplit{
		KgPerMonth: c.CostPerMonth, UsedKgPerMonth: c.UsedPerMonth, IdleKgPerMonth: c.IdlePerMonth,
		GPUIdleKgPerMonth: c.GPUIdlePerMonth, UnmeasuredKgPerMonth: c.UnmeasuredPerMonth,
	}
}

// kgByWorkload is the footprint of each workload and, with an empty name, of
// each namespace. Empty without an estimate.
func (r *CarbonReport) kgByWorkload() map[[2]string]float64 {
	kg := map[[2]string]float64{}
	if r != nil {
		for _, w := range r.Workloads {
			kg[[2]string{w.Namespace, w.Name}] += w.KgPerMonth
			kg[[2]string{w.Namespace}] += w.KgPerMonth
		}
	}
	return kg
}

// kgText follows an amount of money; nothing when there is no estimate.
func kgText(kg float64) string {
	switch {
	case kg <= 0:
		return ""
	case kg < 0.1:
		return ", <0.1 kg CO2e"
	}
	return fmt.Sprintf(", %.1f kg CO2e", kg)
}

// carbonText is the footprint in explain_costs. Nothing without an estimate.
func carbonText(b *strings.Builder, r *CarbonReport) {
	if r == nil || r.KgPerMonth <= 0 {
		return
	}
	fmt.Fprintf(b, "Estimated footprint of the nodes, for a month at this size: about %.1f kg CO2e", r.KgPerMonth)
	if r.UnmeasuredKgPerMonth+r.UnsplitKgPerMonth < r.KgPerMonth*0.11 {
		fmt.Fprintf(b, ", %s of it for what is really used", sharePercent(r.UsedKgPerMonth, r.KgPerMonth))
	}
	b.WriteString(".")
	if r.NotEstimated > 0 {
		fmt.Fprintf(b, " %s no estimate and %s left out.", have(r.NotEstimated, "node"), isAre(r.NotEstimated))
	}
	var top []string
	for _, w := range r.Workloads[:min(len(r.Workloads), 3)] {
		top = append(top, fmt.Sprintf("%s/%s (%.1f kg)", w.Namespace, w.Name, w.KgPerMonth))
	}
	if len(top) > 0 {
		fmt.Fprintf(b, " Most: %s.", strings.Join(top, ", "))
	}
	b.WriteString("\n")
}
