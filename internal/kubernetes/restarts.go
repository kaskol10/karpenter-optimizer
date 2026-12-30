package kubernetes

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ContainerRestart is a container of a running pod that has stopped and was
// started again. Kubernetes only keeps the last stop, and the count since the
// pod was created.
type ContainerRestart struct {
	Namespace      string
	Pod            string
	Workload       string // what the pod belongs to
	Node           string
	Container      string
	Alone          bool // the only container of its pod
	Restarts       int
	PodSince       time.Time
	StoppedAt      time.Time // zero when not known
	Reason         string    // OOMKilled, Error, Completed...
	ExitCode       int
	MemoryLimitGiB float64 // 0 without a limit
	// Waiting is true while Kubernetes holds it back after repeated crashes
	// (CrashLoopBackOff).
	Waiting bool
	// Probe is the liveness or startup probe that failed around the last stop:
	// Kubernetes restarts a container for that. Nil when no event says so.
	Probe *ProbeFailure
}

// NotReadyPod is a running pod that gets no traffic, because a container of it
// does not pass its readiness probe.
type NotReadyPod struct {
	Namespace string
	Pod       string
	Node      string
	Container string
	Alone     bool // the only container of its pod
	Since     time.Time
	Probe     *ProbeFailure // nil when no event tells more
}

// ProbeFailure is what the events of a pod say about a probe that fails.
type ProbeFailure struct {
	Kind           string // Liveness, Readiness or Startup
	Times          int    // 0 when only the stop it caused was written down
	First, Last    time.Time
	Cause          string // in words, empty when not known
	Slow           bool   // it did not answer in time
	TimeoutSeconds int
	Killed         time.Time // when Kubernetes last stopped the container for it
}

// probeSettle is how far the last failure can be from the stop it caused: the
// container gets time to end, and events are written late.
const probeSettle = 5 * time.Minute

// ListRestarts lists the containers of running pods that were restarted, and
// the running pods that are not ready.
func (c *Client) ListRestarts(ctx context.Context) ([]ContainerRestart, []NotReadyPod, error) {
	var out []ContainerRestart
	var notReady []NotReadyPod
	// Without the events the lists are complete, only the cause is missing.
	failures, _ := c.probeFailures(ctx)
	if err := eachPage(func(o metav1.ListOptions) (string, error) {
		l, err := c.clientset.CoreV1().Pods("").List(ctx, o)
		if err != nil {
			return "", err
		}
		for i := range l.Items {
			if pod := &l.Items[i]; pod.Status.Phase == corev1.PodRunning && pod.DeletionTimestamp == nil {
				out = append(out, podRestarts(pod, failures)...)
				if p := podNotReady(pod, failures); p != nil {
					notReady = append(notReady, *p)
				}
			}
		}
		return l.Continue, nil
	}); err != nil {
		return nil, nil, fmt.Errorf("failed to list pods: %w", err)
	}
	return out, notReady, nil
}

// probeKey is a probe of one container.
type probeKey struct{ namespace, pod, container, kind string }

// probeFailures reads the events about probes that fail, and about containers
// stopped for that. Kubernetes keeps an event for about an hour after it was last
// seen, with its count. A kubelet writes only a few events per pod, so the last
// failures before a stop are often missing: the stop itself says it for certain.
func (c *Client) probeFailures(ctx context.Context) (map[probeKey]*ProbeFailure, error) {
	out := map[probeKey]*ProbeFailure{}
	most := map[probeKey]int{}
	read := func(reason string, each func(e *corev1.Event, last time.Time, key probeKey)) error {
		return eachPage(func(o metav1.ListOptions) (string, error) {
			o.FieldSelector = "reason=" + reason
			l, err := c.clientset.CoreV1().Events("").List(ctx, o)
			if err != nil {
				return "", err
			}
			for i := range l.Items {
				e := &l.Items[i]
				if e.Reason != reason {
					continue
				}
				last := e.LastTimestamp.Time
				if last.IsZero() {
					last = e.EventTime.Time
				}
				// spec.containers{app}
				_, container, _ := strings.Cut(strings.TrimSuffix(e.InvolvedObject.FieldPath, "}"), "{")
				each(e, last, probeKey{namespace: e.InvolvedObject.Namespace, pod: e.InvolvedObject.Name, container: container})
			}
			return l.Continue, nil
		})
	}
	err := read("Unhealthy", func(e *corev1.Event, last time.Time, key probeKey) {
		kind, message, ok := strings.Cut(e.Message, " probe ")
		if !ok || (kind != "Liveness" && kind != "Readiness" && kind != "Startup") {
			return
		}
		key.kind = kind
		first, times := e.FirstTimestamp.Time, max(int(e.Count), 1)
		if first.IsZero() {
			first = last
		}
		f := out[key]
		if f == nil {
			f = &ProbeFailure{Kind: kind, First: first, Last: last}
			out[key] = f
		}
		f.Times += times
		if first.Before(f.First) {
			f.First = first
		}
		if last.After(f.Last) {
			f.Last = last
		}
		if times > most[key] { // the usual cause
			most[key] = times
			f.Cause, f.Slow = probeCause(message)
		}
	})
	if err != nil {
		return out, err
	}
	err = read("Killing", func(e *corev1.Event, last time.Time, key probeKey) {
		switch { // "Container app failed liveness probe, will be restarted"
		case strings.Contains(e.Message, " failed liveness probe"):
			key.kind = "Liveness"
		case strings.Contains(e.Message, " failed startup probe"):
			key.kind = "Startup"
		default:
			return
		}
		f := out[key]
		if f == nil {
			f = &ProbeFailure{Kind: key.kind}
			out[key] = f
		}
		if last.After(f.Killed) {
			f.Killed = last
		}
	})
	return out, err
}

// caused is true when the probe is why the container stopped: Kubernetes said
// so, or the probe failed around the stop.
func (f *ProbeFailure) caused(stopped time.Time) bool {
	if !f.Killed.IsZero() && stopped.Sub(f.Killed).Abs() <= probeSettle {
		return true
	}
	return f.Times > 0 && !f.First.After(stopped) && f.Last.After(stopped.Add(-probeSettle))
}

var statusCode = regexp.MustCompile(`statuscode: (\d{3})`)

// probeCause puts the message of a failed probe in words. The answer of the app
// and the output of a command are left out: they can hold anything.
func probeCause(message string) (cause string, slow bool) {
	if m := statusCode.FindStringSubmatch(message); m != nil {
		return "it answers " + m[1], false
	}
	switch {
	case strings.Contains(message, "connection refused"):
		return "nothing listens on its port", false
	case strings.Contains(message, "deadline exceeded"), strings.Contains(message, "timeout"), strings.Contains(message, "timed out"):
		return "", true
	}
	return "", false
}

// failedProbe is what the events say about one probe of a container, with the
// settings of the probe.
func failedProbe(failures map[probeKey]*ProbeFailure, pod *corev1.Pod, container, kind string, probe *corev1.Probe) *ProbeFailure {
	f := failures[probeKey{pod.Namespace, pod.Name, container, kind}]
	if f == nil || probe == nil {
		return nil
	}
	with := *f
	with.TimeoutSeconds = int(probe.TimeoutSeconds)
	return &with
}

func podNotReady(pod *corev1.Pod, failures map[probeKey]*ProbeFailure) *NotReadyPod {
	var since time.Time
	for _, c := range pod.Status.Conditions {
		if c.Type == corev1.PodReady && c.Status == corev1.ConditionFalse {
			since = c.LastTransitionTime.Time
		}
	}
	if since.IsZero() {
		return nil
	}
	for i := range pod.Spec.Containers {
		spec := &pod.Spec.Containers[i]
		for _, s := range pod.Status.ContainerStatuses {
			if s.Name == spec.Name && !s.Ready && s.State.Running != nil && spec.ReadinessProbe != nil {
				return &NotReadyPod{
					Namespace: pod.Namespace, Pod: pod.Name, Node: pod.Spec.NodeName, Container: s.Name, Alone: len(pod.Spec.Containers) == 1,
					Since: since, Probe: failedProbe(failures, pod, s.Name, "Readiness", spec.ReadinessProbe),
				}
			}
		}
	}
	return nil
}

func workloadOf(pod *corev1.Pod) string {
	if info, _ := buildPodInfoFromObject(pod); info != nil && info.WorkloadName != "" {
		return info.WorkloadName
	}
	return pod.Name
}

func podRestarts(pod *corev1.Pod, failures map[probeKey]*ProbeFailure) []ContainerRestart {
	limits := map[string]float64{}
	specs := map[string]corev1.Container{}
	for _, list := range [][]corev1.Container{pod.Spec.InitContainers, pod.Spec.Containers} {
		for _, s := range list {
			specs[s.Name] = s
			limits[s.Name] = gib(*s.Resources.Limits.Memory())
		}
	}
	var out []ContainerRestart
	for _, list := range [][]corev1.ContainerStatus{pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses} {
		for _, s := range list {
			waiting := s.State.Waiting != nil && s.State.Waiting.Reason == "CrashLoopBackOff"
			if s.RestartCount == 0 && !waiting {
				continue
			}
			r := ContainerRestart{
				Namespace: pod.Namespace, Pod: pod.Name, Node: pod.Spec.NodeName, Container: s.Name, Alone: len(pod.Spec.Containers) == 1,
				Workload: workloadOf(pod), Restarts: int(s.RestartCount), PodSince: pod.CreationTimestamp.Time, MemoryLimitGiB: limits[s.Name], Waiting: waiting,
			}
			if t := s.LastTerminationState.Terminated; t != nil {
				r.StoppedAt, r.Reason, r.ExitCode = t.FinishedAt.Time, t.Reason, int(t.ExitCode)
				for kind, probe := range map[string]*corev1.Probe{"Liveness": specs[s.Name].LivenessProbe, "Startup": specs[s.Name].StartupProbe} {
					f := failedProbe(failures, pod, s.Name, kind, probe)
					if f != nil && f.caused(r.StoppedAt) && (r.Probe == nil || f.Killed.After(r.Probe.Killed) || f.Killed.Equal(r.Probe.Killed) && f.Times > r.Probe.Times) {
						r.Probe = f
					}
				}
			}
			out = append(out, r)
		}
	}
	return out
}
