package kubernetes

import (
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestPodHolds(t *testing.T) {
	now := time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC)
	pod := func(name, node string, change ...func(*corev1.Pod)) corev1.Pod {
		p := corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: name, Labels: map[string]string{"app": name}, Annotations: map[string]string{}}}
		p.Spec.NodeName, p.Status.Phase = node, corev1.PodRunning
		start := metav1.NewTime(now.Add(-time.Hour))
		p.Status.StartTime = &start
		for _, c := range change {
			c(&p)
		}
		return p
	}
	stay := func(value string) func(*corev1.Pod) {
		return func(p *corev1.Pod) { p.Annotations[doNotDisrupt] = value }
	}
	unready := func(p *corev1.Pod) {
		p.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionFalse}}
	}
	pdb := func(app string, allowed int32) policyv1.PodDisruptionBudget {
		return policyv1.PodDisruptionBudget{
			ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: app + "-budget"},
			Spec:       policyv1.PodDisruptionBudgetSpec{Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": app}}},
			Status:     policyv1.PodDisruptionBudgetStatus{ExpectedPods: 1, DisruptionsAllowed: allowed},
		}
	}
	always := policyv1.AlwaysAllow
	sick := pdb("sick", 0)
	sick.Spec.UnhealthyPodEvictionPolicy = &always
	twice := pdb("twice", 1)
	twice.Name = "another"
	other := pdb("web", 0)
	other.Namespace = "blog"

	got := podHolds([]corev1.Pod{
		pod("db", "n1"), pod("cache", "n1"), pod("job", "n1", stay("true")), // all three, not only the first
		pod("db", "n2"), pod("db", "n2"), // one budget, named once
		pod("web", "free"), // its budget allows one, and the other is of another namespace
		pod("plain", "free"), pod("plain", "free", stay("30m")), pod("plain", "free", stay("no")),
		pod("db", "free", func(p *corev1.Pod) { p.Status.Phase = corev1.PodSucceeded }),
		pod("db", "free", func(p *corev1.Pod) { p.DeletionTimestamp = &metav1.Time{Time: now} }),
		pod("db", "free", func(p *corev1.Pod) { p.Spec.Tolerations = []corev1.Toleration{{Operator: corev1.TolerationOpExists}} }),
		pod("db", "free", func(p *corev1.Pod) { p.OwnerReferences = []metav1.OwnerReference{{APIVersion: "v1", Kind: "Node"}} }),
		pod("sick", "free", unready), pod("sick", "n3"),
		pod("plain", "n4", stay("2h")),
		pod("twice", "n5"),
		pod("db", ""),
	}, []policyv1.PodDisruptionBudget{pdb("db", 0), pdb("cache", 0), pdb("web", 1), other, sick, pdb("twice", 1), twice}, now)

	want := map[string][]string{
		"n1": {"budget shop/db-budget", "budget shop/cache-budget", "annotation shop/job"},
		"n2": {"budget shop/db-budget"},
		"n3": {"budget shop/sick-budget"},
		"n4": {"annotation shop/plain"},
		"n5": {"blocked "},
	}
	if len(got) != len(want) {
		t.Errorf("nodes = %+v", got)
	}
	for node, holds := range want {
		if len(got[node]) != len(holds) {
			t.Errorf("%s = %+v, want %v", node, got[node], holds)
			continue
		}
		for i, h := range got[node] {
			if h.Kind+" "+h.Object != holds[i] || h.Message == "" {
				t.Errorf("%s[%d] = %+v, want %s", node, i, h, holds[i])
			}
		}
	}
	if c := got["n1"][0].Covers; c == nil || *c != 1 {
		t.Errorf("covers = %v", c)
	}
}
