package api

import "testing"

func TestAttachKeeps(t *testing.T) {
	pod := func(workload string, cpu float64, kind string) TopologyPod {
		p := costPod("shop", workload, cpu, 10, nil)
		p.Name, p.WorkloadName, p.WorkloadType = workload+"-1", workload, kind
		return p
	}
	// Each node has 10 cores. Without big, a's other pods fit on b; without the
	// two quiet ones there is room for a's on b, but one of them is not enough.
	a := costNode("general", 100, pod("big", 6, "deployment"), pod("small", 1, "deployment"), pod("agent", 1, "daemonset"))
	b := costNode("general", 100, pod("web", 3, "deployment"), pod("idle-a", 2, "deployment"), pod("idle-b", 2, "deployment"))
	a.Name, b.Name = "a", "b"
	workload := func(name string, quiet bool) WorkloadCost {
		w := WorkloadCost{Name: name, NodesPerMonth: 10}
		if quiet {
			w.Quiet = &QuietTime{Days: 4}
		}
		return w
	}
	report := func() *CostReport {
		return &CostReport{Namespaces: []NamespaceCost{{Name: "shop", Workloads: []WorkloadCost{
			workload("big", false), workload("small", false), workload("agent", false), workload("web", false), workload("idle-a", true), workload("idle-b", true), workload("gone", false),
		}}}}
	}
	r := report()
	attachKeeps(r, []TopologyNode{a, b})
	for _, w := range r.Namespaces[0].Workloads {
		if (w.Keeps != nil) != (w.Name == "big") {
			t.Errorf("%s keeps %+v", w.Name, w.Keeps)
		}
	}
	if k := r.Namespaces[0].Workloads[0].Keeps; k == nil || k.Nodes != 1 || !near(k.CostPerMonth, 100) || len(k.Names) != 1 || r.Spare != nil {
		t.Errorf("big keeps %+v", k)
	}
	if !r.keepsKnown || r.quietKeeps == nil || r.quietKeeps.Nodes != 1 {
		t.Errorf("the quiet ones keep %+v", r.quietKeeps)
	}

	// A job of the moment is not what keeps the node: it could go already.
	job := pod("cron", 6, "job")
	c := costNode("general", 100, job, pod("small", 1, "deployment"))
	c.Name = "c"
	r = report()
	if attachKeeps(r, []TopologyNode{c, b}); r.Spare == nil || len(r.Spare.Names) != 1 || r.Spare.Names[0] != "c" || r.quietKeeps != nil {
		t.Errorf("with a job: %+v could go already, the quiet ones keep %+v", r.Spare, r.quietKeeps)
	}

	// Nor does a job hide what a workload keeps.
	job.Requests.CPUCores = 2
	d := costNode("general", 100, pod("web", 3, "deployment"), pod("idle-a", 2, "deployment"), pod("idle-b", 2, "deployment"), job)
	d.Name = "d"
	r = report()
	if attachKeeps(r, []TopologyNode{a, d}); r.Namespaces[0].Workloads[0].Keeps == nil || r.quietKeeps == nil {
		t.Errorf("a job hides what is kept: %+v, %+v", r.Namespaces[0].Workloads[0].Keeps, r.quietKeeps)
	}

	a.NodePool, b.NodePool = "", ""
	r = report()
	if attachKeeps(r, []TopologyNode{a, b}); r.keepsKnown || r.Namespaces[0].Workloads[0].Keeps != nil {
		t.Error("nodes that Karpenter does not run were counted")
	}
}
