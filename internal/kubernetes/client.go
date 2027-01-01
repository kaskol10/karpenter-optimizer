package kubernetes

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"bufio"
	"io"

	"github.com/karpenter-optimizer/internal/awspricing"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/client-go/util/homedir"
)

type Client struct {
	clientset       kubernetes.Interface
	dynamicClient   dynamic.Interface
	discoveryClient discovery.DiscoveryInterface
	debug           bool

	karpenterMu       sync.Mutex
	karpenterDetected bool
	karpenterKnown    bool      // the cluster answered: the result stands
	karpenterTriedAt  time.Time // last attempt that got no answer
}

type WorkloadInfo struct {
	Name          string            `json:"name"`
	Namespace     string            `json:"namespace"`
	Type          string            `json:"type"` // deployment, statefulset, daemonset, job
	CPURequest    string            `json:"cpuRequest"`
	MemoryRequest string            `json:"memoryRequest"`
	CPULimit      string            `json:"cpuLimit"`
	MemoryLimit   string            `json:"memoryLimit"`
	Replicas      int32             `json:"replicas"` // For jobs, this is parallelism/completions
	Labels        map[string]string `json:"labels"`
	GPU           int               `json:"gpu"`
	CPUUsed       float64           `json:"cpuUsed,omitempty"`     // Total CPU usage from running pods (resource requests)
	MemoryUsed    float64           `json:"memoryUsed,omitempty"`  // Total Memory usage from running pods (resource requests) in GiB
	RunningPods   int32             `json:"runningPods,omitempty"` // Number of running pods for this workload
	StorageSize   float64           `json:"storageSize,omitempty"` // Total storage size from PVCs in GiB
	StorageUsed   float64           `json:"storageUsed,omitempty"` // Storage usage (if available from metrics) in GiB
	PVCCount      int               `json:"pvcCount,omitempty"`    // Number of PVCs associated with this workload
}

func NewClient(kubeconfigPath, kubeContext string) (*Client, error) {
	return NewClientWithDebug(kubeconfigPath, kubeContext, false)
}

// NewClientWithClientset builds a Client around an existing clientset
// (dependency injection; used by tests and by callers that already hold an
// authenticated clientset). It has no in-cluster/kubeconfig fallback.
func NewClientWithClientset(cs kubernetes.Interface) *Client {
	return &Client{clientset: cs}
}

// ErrNoRawAPI is returned by RawGet when the client has no REST transport
// (the fake clientset used in tests).
var ErrNoRawAPI = errors.New("raw API access is not available")

// RawGet GETs an absolute API path, such as the aggregated metrics.k8s.io
// API, through the clientset's REST client. It lets the app read
// metrics-server without a metrics client dependency.
func (c *Client) RawGet(ctx context.Context, absPath string) ([]byte, error) {
	rc := c.clientset.CoreV1().RESTClient()
	if r, ok := rc.(*rest.RESTClient); !ok || r == nil {
		return nil, ErrNoRawAPI
	}
	return rc.Get().AbsPath(absPath).DoRaw(ctx)
}

func NewClientWithDebug(kubeconfigPath, kubeContext string, debug bool) (*Client, error) {
	var config *rest.Config
	var err error

	// If kubeconfig path is not provided, try to find it
	if kubeconfigPath == "" {
		// First try in-cluster config (if running inside Kubernetes)
		config, err = rest.InClusterConfig()
		if err == nil {
			// Successfully got in-cluster config, use it
			// Note: kubeContext is ignored when using in-cluster config
			if kubeContext != "" {
				return nil, fmt.Errorf("kubecontext cannot be set when using in-cluster config")
			}
		} else {
			// Not in-cluster, use default kubeconfig location
			if home := homedir.HomeDir(); home != "" {
				kubeconfigPath = filepath.Join(home, ".kube", "config")
			} else {
				return nil, fmt.Errorf("kubeconfig path not provided and cannot determine home directory")
			}
		}
	}

	// If we don't have a config yet (not in-cluster), build from kubeconfig file
	if config == nil {
		// If kubeContext is specified, use it
		if kubeContext != "" {
			loadingRules := &clientcmd.ClientConfigLoadingRules{}
			if kubeconfigPath != "" {
				loadingRules.ExplicitPath = kubeconfigPath
			}

			configOverrides := &clientcmd.ConfigOverrides{
				CurrentContext: kubeContext,
			}

			config, err = clientcmd.NewNonInteractiveDeferredLoadingClientConfig(
				loadingRules,
				configOverrides,
			).ClientConfig()
			if err != nil {
				return nil, fmt.Errorf("failed to build kubeconfig with context '%s' (kubeconfig: '%s'): %w", kubeContext, kubeconfigPath, err)
			}
		} else {
			// Build config from kubeconfig file without context override
			config, err = clientcmd.BuildConfigFromFlags("", kubeconfigPath)
			if err != nil {
				return nil, fmt.Errorf("failed to build kubeconfig from '%s': %w. Check that the file exists and is valid", kubeconfigPath, err)
			}
		}
	}

	// Increase client-side rate limits (defaults: 5 QPS, 10 burst).
	// The parallel namespace listing issues up to maxConcurrent*4 calls concurrently;
	// low limits cause artificial multi-second delays per request.
	if config.QPS == 0 {
		config.QPS = 50
	}
	if config.Burst == 0 {
		config.Burst = 100
	}

	clientset, err := kubernetes.NewForConfig(config)
	if err != nil {
		return nil, fmt.Errorf("failed to create clientset: %w", err)
	}

	// All clients created from the same config will use the same QPS/Burst settings
	dynamicClient, err := dynamic.NewForConfig(config)
	if err != nil {
		return nil, fmt.Errorf("failed to create dynamic client: %w", err)
	}

	discoveryClient, err := discovery.NewDiscoveryClientForConfig(config)
	if err != nil {
		return nil, fmt.Errorf("failed to create discovery client: %w", err)
	}

	return &Client{
		clientset:       clientset,
		dynamicClient:   dynamicClient,
		discoveryClient: discoveryClient,
		debug:           debug,
	}, nil
}

// debugLog prints debug messages only if debug logging is enabled
func (c *Client) debugLog(format string, args ...interface{}) {
	if c.debug {
		fmt.Printf(format, args...)
	}
}

func (c *Client) ListNamespaces(ctx context.Context) ([]string, error) {
	namespaces, err := c.clientset.CoreV1().Namespaces().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("failed to list namespaces: %w", err)
	}

	var nsList []string
	for _, ns := range namespaces.Items {
		nsList = append(nsList, ns.Name)
	}

	return nsList, nil
}

func (c *Client) ListWorkloads(ctx context.Context, namespace string) ([]WorkloadInfo, error) {
	var workloads []WorkloadInfo

	// List Deployments
	deployments, err := c.clientset.AppsV1().Deployments(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("failed to list deployments: %w", err)
	}

	for _, dep := range deployments.Items {
		workload := c.extractWorkloadFromDeployment(&dep)
		workloads = append(workloads, workload)
	}

	// List StatefulSets
	statefulSets, err := c.clientset.AppsV1().StatefulSets(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("failed to list statefulsets: %w", err)
	}

	for _, sts := range statefulSets.Items {
		workload := c.extractWorkloadFromStatefulSet(&sts)
		workloads = append(workloads, workload)
	}

	// List DaemonSets
	daemonSets, err := c.clientset.AppsV1().DaemonSets(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("failed to list daemonsets: %w", err)
	}

	for _, ds := range daemonSets.Items {
		workload := c.extractWorkloadFromDaemonSet(&ds)
		workloads = append(workloads, workload)
	}

	// List Jobs
	jobs, err := c.clientset.BatchV1().Jobs(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("failed to list jobs: %w", err)
	}

	for _, job := range jobs.Items {
		workload := c.extractWorkloadFromJob(&job)
		workloads = append(workloads, workload)
	}

	return workloads, nil
}

// calculateWorkloadsUsageBatch calculates CPU and memory usage for all workloads efficiently
// by fetching all pods once and matching them to workloads
func (c *Client) calculateWorkloadsUsageBatch(ctx context.Context, workloads []WorkloadInfo) ([]WorkloadInfo, error) {
	// Create a map to track workload usage
	usageMap := make(map[string]*struct {
		cpuUsed     float64
		memoryUsed  float64
		runningPods int32
	})

	// Initialize usage map for all workloads
	for i := range workloads {
		key := fmt.Sprintf("%s/%s/%s", workloads[i].Namespace, workloads[i].Type, workloads[i].Name)
		usageMap[key] = &struct {
			cpuUsed     float64
			memoryUsed  float64
			runningPods int32
		}{}
	}

	// Fetch all pods from all namespaces once (much faster than per-namespace)
	// Note: We filter out Succeeded/Failed pods in the loop below to reduce processing
	allPods, err := c.clientset.CoreV1().Pods("").List(ctx, metav1.ListOptions{})
	if err != nil {
		// If we can't get pods, return workloads without usage data
		// Don't fail the entire request if pod fetching fails
		return workloads, nil
	}

	// Process all pods once and match to workloads
	for _, pod := range allPods.Items {
		// Skip pods that are being terminated
		if pod.DeletionTimestamp != nil {
			continue
		}

		// Skip pods in terminal states
		if pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed {
			continue
		}

		// Only count pods that are actually scheduled
		if pod.Spec.NodeName == "" {
			continue
		}

		// Extract workload info from pod owner references
		var workloadKey string
	ownerLoop:
		for _, owner := range pod.OwnerReferences {
			switch owner.Kind {
			case "ReplicaSet":
				// ReplicaSet name format: workloadname-randomstring
				parts := strings.Split(owner.Name, "-")
				if len(parts) > 1 {
					workloadName := strings.Join(parts[:len(parts)-1], "-")
					workloadKey = fmt.Sprintf("%s/deployment/%s", pod.Namespace, workloadName)
					break ownerLoop
				}
			case "StatefulSet":
				workloadKey = fmt.Sprintf("%s/statefulset/%s", pod.Namespace, owner.Name)
				break ownerLoop
			case "DaemonSet":
				workloadKey = fmt.Sprintf("%s/daemonset/%s", pod.Namespace, owner.Name)
				break ownerLoop
			case "Job":
				workloadKey = fmt.Sprintf("%s/job/%s", pod.Namespace, owner.Name)
				break ownerLoop
			}
		}

		if workloadKey == "" {
			continue
		}

		// Check if this workload is in our list
		usage, exists := usageMap[workloadKey]
		if !exists {
			continue
		}

		// Count this pod
		usage.runningPods++

		// Aggregate resource requests from containers (exclude init containers)
		for _, container := range pod.Spec.Containers {
			if cpuReq := container.Resources.Requests[corev1.ResourceCPU]; !cpuReq.IsZero() {
				usage.cpuUsed += float64(cpuReq.MilliValue()) / 1000.0 // Convert millicores to cores
			}
			if memReq := container.Resources.Requests[corev1.ResourceMemory]; !memReq.IsZero() {
				usage.memoryUsed += float64(memReq.Value()) / (1024.0 * 1024.0 * 1024.0) // Convert bytes to GiB
			}
		}
	}

	// Update workloads with calculated usage
	for i := range workloads {
		key := fmt.Sprintf("%s/%s/%s", workloads[i].Namespace, workloads[i].Type, workloads[i].Name)
		if usage, exists := usageMap[key]; exists {
			workloads[i].CPUUsed = usage.cpuUsed
			workloads[i].MemoryUsed = usage.memoryUsed
			workloads[i].RunningPods = usage.runningPods
		}
	}

	return workloads, nil
}

// calculateWorkloadsStorage calculates PVC storage for all workloads
func (c *Client) calculateWorkloadsStorage(ctx context.Context, workloads []WorkloadInfo) ([]WorkloadInfo, error) {
	// Create a map to track workload storage
	storageMap := make(map[string]*struct {
		storageSize float64
		pvcCount    int
	})

	// Initialize storage map for all workloads
	for i := range workloads {
		key := fmt.Sprintf("%s/%s/%s", workloads[i].Namespace, workloads[i].Type, workloads[i].Name)
		storageMap[key] = &struct {
			storageSize float64
			pvcCount    int
		}{}
	}

	// Fetch all PVCs from all namespaces once
	allPVCs, err := c.clientset.CoreV1().PersistentVolumeClaims("").List(ctx, metav1.ListOptions{})
	if err != nil {
		// If we can't get PVCs, return workloads without storage data
		return workloads, nil
	}

	// Build volumeClaimTemplate map with one cluster-wide List() instead of N individual Get() calls.
	statefulSetMap := make(map[string]map[string]bool) // "namespace/name" -> set of PVC template names
	hasStatefulSets := false
	for _, w := range workloads {
		if w.Type == "statefulset" {
			hasStatefulSets = true
			break
		}
	}
	if hasStatefulSets {
		allSTS, err := c.clientset.AppsV1().StatefulSets("").List(ctx, metav1.ListOptions{})
		if err == nil {
			for i := range allSTS.Items {
				sts := &allSTS.Items[i]
				key := fmt.Sprintf("%s/%s", sts.Namespace, sts.Name)
				templateNames := make(map[string]bool)
				for _, vct := range sts.Spec.VolumeClaimTemplates {
					templateNames[vct.Name] = true
				}
				statefulSetMap[key] = templateNames
			}
		}
	}

	// Process all PVCs and match to workloads
	for _, pvc := range allPVCs.Items {
		// Skip PVCs that are being deleted
		if pvc.DeletionTimestamp != nil {
			continue
		}

		// Get storage size from PVC spec
		var storageSize float64
		if storageReq := pvc.Spec.Resources.Requests[corev1.ResourceStorage]; !storageReq.IsZero() {
			storageSize = float64(storageReq.Value()) / (1024.0 * 1024.0 * 1024.0) // Convert bytes to GiB
		}

		// Match PVC to workload
		matched := false
		for key, storage := range storageMap {
			parts := strings.Split(key, "/")
			if len(parts) != 3 {
				continue
			}
			namespace := parts[0]
			workloadType := parts[1]
			workloadName := parts[2]

			// Skip if namespace doesn't match
			if pvc.Namespace != namespace {
				continue
			}

			// For StatefulSets, use volumeClaimTemplate matching
			if workloadType == "statefulset" {
				stsKey := fmt.Sprintf("%s/%s", namespace, workloadName)
				if templateNames, exists := statefulSetMap[stsKey]; exists {
					// StatefulSet PVC pattern: {pvc-template-name}-{statefulset-name}-{ordinal}
					pvcName := pvc.Name
					for templateName := range templateNames {
						// Check if PVC name starts with template name and contains workload name
						expectedPrefix := templateName + "-" + workloadName + "-"
						if strings.HasPrefix(pvcName, expectedPrefix) {
							// Extract ordinal (last part after prefix)
							suffix := strings.TrimPrefix(pvcName, expectedPrefix)
							if _, err := strconv.Atoi(suffix); err == nil {
								// Valid StatefulSet PVC
								storage.storageSize += storageSize
								storage.pvcCount++
								matched = true
								break
							}
						}
						// Also check reverse pattern: {workload-name}-{template-name}-{ordinal}
						expectedPrefix2 := workloadName + "-" + templateName + "-"
						if strings.HasPrefix(pvcName, expectedPrefix2) {
							suffix := strings.TrimPrefix(pvcName, expectedPrefix2)
							if _, err := strconv.Atoi(suffix); err == nil {
								storage.storageSize += storageSize
								storage.pvcCount++
								matched = true
								break
							}
						}
					}
				}
				if matched {
					break
				}
			}

			// Match by labels (common pattern: app.kubernetes.io/instance or app label)
			if !matched && pvc.Labels != nil {
				// Check for common workload labels
				if instance := pvc.Labels["app.kubernetes.io/instance"]; instance == workloadName {
					storage.storageSize += storageSize
					storage.pvcCount++
					matched = true
					break
				}
				if app := pvc.Labels["app"]; app == workloadName {
					storage.storageSize += storageSize
					storage.pvcCount++
					matched = true
					break
				}
				// Check for workload-specific labels
				if workloadType == "statefulset" {
					if stsName := pvc.Labels["app.kubernetes.io/name"]; stsName == workloadName {
						storage.storageSize += storageSize
						storage.pvcCount++
						matched = true
						break
					}
				}
			}
		}
	}

	// Update workloads with calculated storage
	for i := range workloads {
		key := fmt.Sprintf("%s/%s/%s", workloads[i].Namespace, workloads[i].Type, workloads[i].Name)
		if storage, exists := storageMap[key]; exists {
			workloads[i].StorageSize = storage.storageSize
			workloads[i].PVCCount = storage.pvcCount
		}
	}

	return workloads, nil
}

// ListAllWorkloads lists all workloads across all namespaces in the cluster
func (c *Client) ListAllWorkloads(ctx context.Context) ([]WorkloadInfo, error) {
	// Initialize as empty slice (not nil) to ensure JSON serializes as [] not null
	allWorkloads := make([]WorkloadInfo, 0)

	// List all namespaces
	namespaces, err := c.ListNamespaces(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list namespaces: %w", err)
	}

	if len(namespaces) == 0 {
		return allWorkloads, nil
	}

	// Filter out system namespaces first
	userNamespaces := make([]string, 0, len(namespaces))
	for _, ns := range namespaces {
		if ns == "kube-system" || ns == "kube-public" || ns == "kube-node-lease" {
			continue
		}
		userNamespaces = append(userNamespaces, ns)
	}

	// List workloads concurrently across namespaces with bounded parallelism.
	type nsResult struct {
		ns        string
		workloads []WorkloadInfo
		err       error
	}

	const maxConcurrent = 10
	sem := make(chan struct{}, maxConcurrent)
	results := make(chan nsResult, len(userNamespaces))

	var wg sync.WaitGroup
	for _, ns := range userNamespaces {
		wg.Add(1)
		go func(namespace string) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				results <- nsResult{ns: namespace, err: ctx.Err()}
				return
			}
			workloads, err := c.ListWorkloads(ctx, namespace)
			results <- nsResult{ns: namespace, workloads: workloads, err: err}
		}(ns)
	}

	// Close results channel once all goroutines complete
	go func() {
		wg.Wait()
		close(results)
	}()

	// Collect results
	var errors []string
	successfulNamespaces := 0
	for result := range results {
		if result.err != nil {
			errors = append(errors, fmt.Sprintf("namespace %s: %v", result.ns, result.err))
			continue
		}
		successfulNamespaces++
		allWorkloads = append(allWorkloads, result.workloads...)
	}

	// If we have no workloads and errors from all namespaces, return an error
	// This helps diagnose permission issues
	if len(allWorkloads) == 0 && successfulNamespaces == 0 && len(errors) > 0 {
		// Limit error messages to first 5 to avoid huge error strings
		maxErrors := 5
		if len(errors) < maxErrors {
			maxErrors = len(errors)
		}
		return nil, fmt.Errorf("failed to list workloads from any namespace (checked %d namespaces). First errors: %s", len(userNamespaces), strings.Join(errors[:maxErrors], "; "))
	}

	// Calculate usage for all workloads in batch (much faster - single pod fetch)
	allWorkloads, _ = c.calculateWorkloadsUsageBatch(ctx, allWorkloads)

	// Calculate PVC storage for all workloads
	allWorkloads, _ = c.calculateWorkloadsStorage(ctx, allWorkloads)

	return allWorkloads, nil
}

func (c *Client) GetWorkload(ctx context.Context, namespace, name, workloadType string) (*WorkloadInfo, error) {
	switch workloadType {
	case "deployment":
		dep, err := c.clientset.AppsV1().Deployments(namespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return nil, fmt.Errorf("failed to get deployment: %w", err)
		}
		workload := c.extractWorkloadFromDeployment(dep)
		return &workload, nil
	case "statefulset":
		sts, err := c.clientset.AppsV1().StatefulSets(namespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return nil, fmt.Errorf("failed to get statefulset: %w", err)
		}
		workload := c.extractWorkloadFromStatefulSet(sts)
		return &workload, nil
	case "daemonset":
		ds, err := c.clientset.AppsV1().DaemonSets(namespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return nil, fmt.Errorf("failed to get daemonset: %w", err)
		}
		workload := c.extractWorkloadFromDaemonSet(ds)
		return &workload, nil
	case "job":
		job, err := c.clientset.BatchV1().Jobs(namespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return nil, fmt.Errorf("failed to get job: %w", err)
		}
		workload := c.extractWorkloadFromJob(job)
		return &workload, nil
	default:
		return nil, fmt.Errorf("unsupported workload type: %s", workloadType)
	}
}

func (c *Client) extractWorkloadFromDeployment(dep *appsv1.Deployment) WorkloadInfo {
	workload := WorkloadInfo{
		Name:      dep.Name,
		Namespace: dep.Namespace,
		Type:      "deployment",
		Replicas:  *dep.Spec.Replicas,
		Labels:    dep.Labels,
	}

	c.extractResourcesFromPodSpec(&dep.Spec.Template.Spec, &workload)
	return workload
}

func (c *Client) extractWorkloadFromStatefulSet(sts *appsv1.StatefulSet) WorkloadInfo {
	workload := WorkloadInfo{
		Name:      sts.Name,
		Namespace: sts.Namespace,
		Type:      "statefulset",
		Replicas:  *sts.Spec.Replicas,
		Labels:    sts.Labels,
	}

	c.extractResourcesFromPodSpec(&sts.Spec.Template.Spec, &workload)
	return workload
}

func (c *Client) extractWorkloadFromDaemonSet(ds *appsv1.DaemonSet) WorkloadInfo {
	workload := WorkloadInfo{
		Name:      ds.Name,
		Namespace: ds.Namespace,
		Type:      "daemonset",
		Replicas:  0, // DaemonSets run on all nodes
		Labels:    ds.Labels,
	}

	c.extractResourcesFromPodSpec(&ds.Spec.Template.Spec, &workload)
	return workload
}

func (c *Client) extractWorkloadFromJob(job *batchv1.Job) WorkloadInfo {
	workload := WorkloadInfo{
		Name:      job.Name,
		Namespace: job.Namespace,
		Type:      "job",
		Labels:    job.Labels,
	}

	// For Jobs, use parallelism or completions as replicas equivalent
	if job.Spec.Parallelism != nil {
		workload.Replicas = *job.Spec.Parallelism
	} else if job.Spec.Completions != nil {
		workload.Replicas = *job.Spec.Completions
	} else {
		workload.Replicas = 1 // Default to 1 if not specified
	}

	c.extractResourcesFromPodSpec(&job.Spec.Template.Spec, &workload)
	return workload
}

func (c *Client) extractResourcesFromPodSpec(podSpec *corev1.PodSpec, workload *WorkloadInfo) {
	var totalCPURequest, totalMemoryRequest, totalCPULimit, totalMemoryLimit resource.Quantity
	var gpuCount int

	// Only process regular containers (exclude init containers) to match node usage calculation
	// Init containers are transient and don't contribute to steady-state resource usage
	for _, container := range podSpec.Containers {
		// Sum up requests (primary metric, matching eks-node-viewer and node usage)
		if cpuReq := container.Resources.Requests[corev1.ResourceCPU]; !cpuReq.IsZero() {
			totalCPURequest.Add(cpuReq)
		}
		if memReq := container.Resources.Requests[corev1.ResourceMemory]; !memReq.IsZero() {
			totalMemoryRequest.Add(memReq)
		}

		// Sum up limits (kept for backward compatibility, but not used for recommendations)
		if cpuLimit := container.Resources.Limits[corev1.ResourceCPU]; !cpuLimit.IsZero() {
			totalCPULimit.Add(cpuLimit)
		}
		if memLimit := container.Resources.Limits[corev1.ResourceMemory]; !memLimit.IsZero() {
			totalMemoryLimit.Add(memLimit)
		}

		// Check for GPU resources (prefer requests, fallback to limits)
		if gpuReq := container.Resources.Requests["nvidia.com/gpu"]; !gpuReq.IsZero() {
			gpuCount += int(gpuReq.Value())
		} else if gpuLimit := container.Resources.Limits["nvidia.com/gpu"]; !gpuLimit.IsZero() {
			gpuCount += int(gpuLimit.Value())
		}
	}

	// Convert to string format
	if !totalCPURequest.IsZero() {
		workload.CPURequest = totalCPURequest.String()
	}
	if !totalMemoryRequest.IsZero() {
		workload.MemoryRequest = totalMemoryRequest.String()
	}
	if !totalCPULimit.IsZero() {
		workload.CPULimit = totalCPULimit.String()
	}
	if !totalMemoryLimit.IsZero() {
		workload.MemoryLimit = totalMemoryLimit.String()
	}
	workload.GPU = gpuCount
}

// GPUDevice is a single (possibly fractional) GPU allocation on a pod, parsed
// from the HAMi/KAI `hami.io/vgpu-devices-allocated` annotation.
type GPUDevice struct {
	UUID      string `json:"uuid"`
	Model     string `json:"model"`
	MemoryMiB int    `json:"memoryMiB"`
	Index     int    `json:"index"`
}

// hamiVGPUDevicesAnnotation is set by HAMi/KAI on pods once vGPU devices are
// allocated. Format (semicolon-delimited, entries may carry a trailing colon):
//
//	;GPU-<uuid>,<model>,<memoryMiB>,<index>:;
const hamiVGPUDevicesAnnotation = "hami.io/vgpu-devices-allocated"

// parseHamiVGPUDevices parses the hami.io/vgpu-devices-allocated annotation.
// Malformed entries are skipped; an empty/absent annotation yields nil.
func parseHamiVGPUDevices(annotation string) []GPUDevice {
	if annotation == "" {
		return nil
	}
	var devices []GPUDevice
	for _, part := range strings.Split(annotation, ";") {
		entry := strings.TrimSuffix(strings.TrimSpace(part), ":")
		if entry == "" {
			continue
		}
		fields := strings.Split(entry, ",")
		if len(fields) < 4 {
			continue // not a well-formed device entry
		}
		mem, err := strconv.Atoi(strings.TrimSpace(fields[2]))
		if err != nil {
			continue
		}
		idx, err := strconv.Atoi(strings.TrimSpace(fields[3]))
		if err != nil {
			idx = 0
		}
		devices = append(devices, GPUDevice{
			UUID:      strings.TrimSpace(fields[0]),
			Model:     strings.TrimSpace(fields[1]),
			MemoryMiB: mem,
			Index:     idx,
		})
	}
	if len(devices) == 0 {
		return nil
	}
	return devices
}

// hamiDeviceMemoryMiB returns the total memory (MiB) actually allocated to a pod
// per its hami.io/vgpu-devices-allocated annotation, or 0 when absent.
func hamiDeviceMemoryMiB(pod *corev1.Pod) float64 {
	devices := parseHamiVGPUDevices(pod.Annotations[hamiVGPUDevicesAnnotation])
	if devices == nil {
		return 0
	}
	var total float64
	for _, d := range devices {
		total += float64(d.MemoryMiB)
	}
	return total
}

// NodeInfo represents actual node information from the cluster
type NodeInfo struct {
	Name         string     `json:"name"`
	NodePool     string     `json:"nodePool"`
	NodeGroup    string     `json:"nodeGroup,omitempty"` // the provider's node group, for nodes without a NodePool
	InstanceType string     `json:"instanceType"`
	CapacityType string     `json:"capacityType"`           // spot, on-demand
	Architecture string     `json:"architecture"`           // amd64, arm64
	Zone         string     `json:"zone,omitempty"`         // Availability zone
	CPUUsage     *NodeUsage `json:"cpuUsage,omitempty"`     // CPU usage information
	MemoryUsage  *NodeUsage `json:"memoryUsage,omitempty"`  // Memory usage information
	PodCount     int        `json:"podCount"`               // Number of pods scheduled on this node
	PodNames     []string   `json:"podNames,omitempty"`     // Names of pods running on this node (namespace/name format)
	CreationTime string     `json:"creationTime,omitempty"` // Node creation timestamp
	GPUCapacity  float64    `json:"gpuCapacity,omitempty"`  // Total nvidia.com/gpu capacity (node label preferred, else Status.Capacity)
	GPUAllocated float64    `json:"gpuAllocated,omitempty"` // nvidia.com/gpu allocated to scheduled pods
	GPUModel     string     `json:"gpuModel,omitempty"`     // GPU model from nvidia.com/gpu.product label
	// GPUMemTotalMiB is total GPU memory on the node in MiB (0 when unknown).
	GPUMemTotalMiB float64 `json:"gpuMemTotalMiB,omitempty"`
	// GPUMemAllocatedMiB is GPU memory allocated to scheduled pods in MiB.
	GPUMemAllocatedMiB float64 `json:"gpuMemAllocatedMiB,omitempty"`
	// GPUPods is the number of scheduled pods requesting at least one GPU.
	GPUPods int `json:"gpuPods,omitempty"`
	// HamiDetected is true when the node shows signs of HAMi/KAI fractional
	// GPU sharing (nvidia.com/gpumem capacity or any pod's gpumem req/limit,
	// or a hami.io/vgpu-devices-allocated annotation).
	HamiDetected bool `json:"hamiDetected,omitempty"`
	// NotReady is set when the node's Ready condition is not True: the kubelet
	// reports a problem or has stopped reporting.
	NotReady *NodeNotReady `json:"notReady,omitempty"`
	// LeavingSince is when the node was marked for deletion (RFC3339). It
	// takes no new pods, but its pods run and it is paid for until it is gone,
	// which can take weeks when something blocks the drain.
	LeavingSince string `json:"leavingSince,omitempty"`
	// Pods is what sizing needs to know about the node's pods.
	Pods NodePodRequests `json:"-"`
	// MaxPods is how many pods the kubelet takes; 0 when it does not say.
	MaxPods int `json:"-"`
	// PodsUnknown is true when the pods could not be listed: the node then
	// looks empty without being so.
	PodsUnknown bool `json:"-"`
	// Unschedulable is true for a cordoned node, and Taints are the node's own
	// (NodePoolInfo.Taints are the NodePool's).
	Unschedulable bool    `json:"-"`
	Taints        []Taint `json:"-"`
}

// StayingNodes leaves out the nodes that are being removed.
func StayingNodes(nodes []NodeInfo) []NodeInfo {
	staying := make([]NodeInfo, 0, len(nodes))
	for _, n := range nodes {
		if n.LeavingSince == "" {
			staying = append(staying, n)
		}
	}
	return staying
}

// NodePodRequests splits a node's requests: DaemonSet pods, which every node
// carries, and the largest of the others. CPU in cores, memory in GiB.
type NodePodRequests struct {
	DaemonSetCPU, DaemonSetMemory float64
	LargestCPU, LargestMemory     float64
	DaemonSets, Others            int // pods
}

// add counts one pod that requests cpu cores and memory GiB.
func (r *NodePodRequests) add(pod *corev1.Pod, cpu, memory float64) {
	for _, owner := range pod.OwnerReferences {
		if owner.Kind == "DaemonSet" {
			r.DaemonSetCPU += cpu
			r.DaemonSetMemory += memory
			r.DaemonSets++
			return
		}
	}
	r.Others++
	r.LargestCPU = max(r.LargestCPU, cpu)
	r.LargestMemory = max(r.LargestMemory, memory)
}

// NodeNotReady says since when a node has not been Ready, and why.
type NodeNotReady struct {
	Since  string `json:"since,omitempty"`  // RFC3339
	Reason string `json:"reason,omitempty"` // e.g. NodeStatusUnknown, KubeletNotReady
}

// nodeNotReady returns nil for a Ready node, and for one that carries no Ready
// condition at all: nothing is known to be wrong with it.
func nodeNotReady(node *corev1.Node) *NodeNotReady {
	for _, cond := range node.Status.Conditions {
		if cond.Type != corev1.NodeReady {
			continue
		}
		if cond.Status == corev1.ConditionTrue {
			return nil
		}
		nr := &NodeNotReady{Reason: cond.Reason}
		if !cond.LastTransitionTime.IsZero() {
			nr.Since = cond.LastTransitionTime.UTC().Format(time.RFC3339)
		}
		return nr
	}
	return nil
}

// NodeUsage represents resource usage for a node
type NodeUsage struct {
	Used        float64 `json:"used"`        // Used resources (CPU cores or Memory GiB)
	Capacity    float64 `json:"capacity"`    // Total capacity
	Allocatable float64 `json:"allocatable"` // Allocatable resources
	Percent     float64 `json:"percent"`     // Usage percentage (0-100)
}

// Taint represents a Kubernetes taint
type Taint struct {
	Key    string `json:"key"`
	Value  string `json:"value,omitempty"`
	Effect string `json:"effect"` // NoSchedule, PreferNoSchedule, NoExecute
}

// NodePoolInfo represents a Karpenter NodePool configuration
type NodePoolInfo struct {
	Name          string            `json:"name"`
	InstanceTypes []string          `json:"instanceTypes"`
	CapacityType  string            `json:"capacityType"` // spot, on-demand, or both
	Architecture  string            `json:"architecture"` // amd64, arm64
	MinSize       int               `json:"minSize"`
	MaxSize       int               `json:"maxSize"`
	Labels        map[string]string `json:"labels"`
	Requirements  map[string]string `json:"requirements"`            // Node requirements
	Taints        []Taint           `json:"taints,omitempty"`        // Node taints
	EstimatedCost float64           `json:"estimatedCost"`           // Cost per hour per instance type
	PricingSource string            `json:"pricingSource,omitempty"` // Source of pricing data (aws-pricing-api, hardcoded, etc.)
	CostUnknown   bool              `json:"costUnknown,omitempty"`   // true when some nodes in this pool could not be priced (EstimatedCost is a partial sum)
	CurrentNodes  int               `json:"currentNodes"`            // Actual number of nodes in the cluster
	PodCount      int               `json:"podCount"`                // Total number of pods across all nodes in this NodePool
	ActualNodes   []NodeInfo        `json:"actualNodes,omitempty"`   // Actual node details
	// Selectors for matching workloads to this NodePool
	Selector map[string]string `json:"selector,omitempty"` // NodePool selector labels
	// RawRequirements is the requirements block as written in the NodePool and
	// RequirementsPath where it is; empty when it is not in the usual place.
	RawRequirements  []interface{} `json:"-"`
	RequirementsPath string        `json:"-"`
}

// ListNodePools lists all Karpenter NodePools in the cluster
func (c *Client) ListNodePools(ctx context.Context) ([]NodePoolInfo, error) {
	// First, try to discover the actual resource name and version
	gvr, err := c.discoverNodePoolResource(ctx)
	if err != nil {
		// If discovery fails, try common versions
		gvr = schema.GroupVersionResource{
			Group:    "karpenter.sh",
			Version:  "v1",
			Resource: "nodepools",
		}
	}

	var nodePools *unstructured.UnstructuredList
	var lastErr error

	// Try discovered version first, then fallback versions
	versions := []string{gvr.Version, "v1", "v1beta1", "v1alpha1"}

	for _, version := range versions {
		gvr.Version = version
		nodePools, err = c.dynamicClient.Resource(gvr).List(ctx, metav1.ListOptions{})
		if err == nil {
			break
		}
		lastErr = err
	}

	if nodePools == nil {
		return nil, fmt.Errorf("failed to list nodepools (tried versions: %v). Last error: %w. Check RBAC permissions: kubectl auth can-i list nodepools.karpenter.sh", versions, lastErr)
	}

	var result []NodePoolInfo
	for _, item := range nodePools.Items {
		np, err := c.parseNodePool(&item)
		if err != nil {
			// Log error but continue with other nodepools
			// Create a minimal NodePoolInfo to ensure all NodePools are returned
			fmt.Printf("Warning: Failed to parse NodePool %s: %v. Creating minimal entry.\n", item.GetName(), err)
			// Create minimal NodePool with just the name so it's not lost
			minimalNP := &NodePoolInfo{
				Name:          item.GetName(),
				Labels:        item.GetLabels(),
				Requirements:  make(map[string]string),
				Selector:      make(map[string]string),
				InstanceTypes: []string{},
				CapacityType:  "spot",  // Default
				Architecture:  "amd64", // Default
			}
			result = append(result, *minimalNP)
			continue
		}
		result = append(result, *np)
	}

	// Get actual node information with usage data (including pod counts) for each NodePool
	allNodes, err := c.GetAllNodesWithUsage(ctx)
	if err == nil {
		// Group nodes by NodePool
		nodesByPool := make(map[string][]NodeInfo)
		for _, node := range allNodes {
			if node.NodePool != "" {
				nodesByPool[node.NodePool] = append(nodesByPool[node.NodePool], node)
			}
		}

		// Update NodePool info with actual nodes and calculate total pod count
		for i := range result {
			if nodes, ok := nodesByPool[result[i].Name]; ok {
				result[i].CurrentNodes = len(nodes)
				result[i].ActualNodes = nodes
				// Calculate total pod count for this NodePool
				totalPodCount := 0
				for _, node := range nodes {
					totalPodCount += node.PodCount
				}
				result[i].PodCount = totalPodCount
			}
		}
	}

	c.debugLog("Successfully parsed %d out of %d NodePools\n", len(result), len(nodePools.Items))
	return result, nil
}

// getAllNodes gets all nodes from the cluster with their NodePool and instance type information
// Deprecated: Use GetAllNodesWithUsage instead
//
//nolint:unused // Kept for potential future use
func (c *Client) getAllNodes(ctx context.Context) ([]NodeInfo, error) {
	nodes, err := c.clientset.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("failed to list nodes: %w", err)
	}

	var nodeInfos []NodeInfo
	for _, node := range nodes.Items {
		nodeInfo := NodeInfo{
			Name:         node.Name,
			NodePool:     node.Labels["karpenter.sh/nodepool"],
			InstanceType: node.Labels["node.kubernetes.io/instance-type"],
			Architecture: node.Labels["kubernetes.io/arch"],
		}

		// Determine capacity type from labels
		if capacityType, ok := node.Labels["karpenter.sh/capacity-type"]; ok {
			nodeInfo.CapacityType = capacityType
		} else {
			// Try to infer from other labels
			nodeInfo.CapacityType = "on-demand" // Default
		}

		nodeInfos = append(nodeInfos, nodeInfo)
	}

	return nodeInfos, nil
}

// nodeCapacityType returns the Karpenter capacity-type label of a node
// (defaults to "on-demand" when the label is absent).
func nodeCapacityType(node *corev1.Node) string {
	if ct, ok := node.Labels["karpenter.sh/capacity-type"]; ok && ct != "" {
		return ct
	}
	return "on-demand"
}

// fetchPodsForNodeWithRetry fetches pods for a node with retry logic and exponential backoff
func (c *Client) fetchPodsForNodeWithRetry(ctx context.Context, nodeName string, maxRetries int) (*corev1.PodList, error) {
	var lastErr error
	backoff := 100 * time.Millisecond // Start with 100ms

	for attempt := 0; attempt < maxRetries; attempt++ {
		if attempt > 0 {
			// Wait before retry with exponential backoff
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(backoff):
				backoff = time.Duration(float64(backoff) * 1.5) // Exponential backoff
				if backoff > 2*time.Second {
					backoff = 2 * time.Second // Cap at 2 seconds
				}
			}
		}

		pods, err := c.clientset.CoreV1().Pods("").List(ctx, metav1.ListOptions{
			FieldSelector: fmt.Sprintf("spec.nodeName=%s", nodeName),
		})

		if err == nil {
			return pods, nil
		}

		lastErr = err
		// Check if it's a rate limit error or context deadline - retry these
		if strings.Contains(err.Error(), "rate limiter") || strings.Contains(err.Error(), "deadline") {
			// Continue to retry
			continue
		}
		// For other errors, don't retry
		return nil, err
	}

	return nil, fmt.Errorf("failed after %d retries: %w", maxRetries, lastErr)
}

// GetAllNodesWithUsage gets all nodes with resource usage information. Nodes
// that are being removed are included, with LeavingSince set: callers that look
// for room or judge a pool's size must leave them out (StayingNodes).
func (c *Client) GetAllNodesWithUsage(ctx context.Context) ([]NodeInfo, error) {
	nodes, err := c.clientset.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("failed to list nodes: %w", err)
	}

	// Pre-allocate slice with known capacity to reduce memory allocations
	nodeInfos := make([]NodeInfo, 0, len(nodes.Items))
	for _, node := range nodes.Items {
		// Extract zone from labels (try both standard and beta labels)
		zone := node.Labels["topology.kubernetes.io/zone"]
		if zone == "" {
			zone = node.Labels["failure-domain.beta.kubernetes.io/zone"]
		}

		// Create a fresh nodeInfo struct for each node to avoid any potential data reuse
		nodeInfo := NodeInfo{
			Name:         node.Name,
			NodePool:     node.Labels["karpenter.sh/nodepool"],
			NodeGroup:    nodeGroup(node.Labels),
			InstanceType: node.Labels["node.kubernetes.io/instance-type"],
			CapacityType: placementCapacityType(node.Labels),
			Architecture: node.Labels["kubernetes.io/arch"],
			Zone:         zone,
			CPUUsage:     nil, // Explicitly initialize to nil
			MemoryUsage:  nil, // Explicitly initialize to nil
			NotReady:     nodeNotReady(&node),
			MaxPods:      int(node.Status.Allocatable.Pods().Value()),

			Unschedulable: node.Spec.Unschedulable,
		}
		if node.DeletionTimestamp != nil {
			nodeInfo.LeavingSince = node.DeletionTimestamp.UTC().Format(time.RFC3339)
		}
		for _, t := range node.Spec.Taints {
			nodeInfo.Taints = append(nodeInfo.Taints, Taint{Key: t.Key, Value: t.Value, Effect: string(t.Effect)})
		}

		// Extract CPU capacity and allocatable
		var cpuCapacity, cpuAllocatable float64
		if cpuCap, ok := node.Status.Capacity[corev1.ResourceCPU]; ok {
			cpuCapacity = float64(cpuCap.MilliValue()) / 1000.0 // Convert millicores to cores
		}
		if cpuAlloc, ok := node.Status.Allocatable[corev1.ResourceCPU]; ok {
			cpuAllocatable = float64(cpuAlloc.MilliValue()) / 1000.0
		}

		// Extract Memory capacity and allocatable
		var memCapacity, memAllocatable float64
		if memCap, ok := node.Status.Capacity[corev1.ResourceMemory]; ok {
			memCapacity = float64(memCap.Value()) / (1024.0 * 1024.0 * 1024.0) // Convert bytes to GiB
		}
		if memAlloc, ok := node.Status.Allocatable[corev1.ResourceMemory]; ok {
			memAllocatable = float64(memAlloc.Value()) / (1024.0 * 1024.0 * 1024.0)
		}

		// Extract GPU count and model. The nvidia.com/gpu.count label (set by
		// HAMi/KAI or gpu-feature-discovery) is authoritative; Status.Capacity
		// can be inflated by MIG/time-slicing (e.g. 20 vs 2 physical GPUs).
		var gpuCapacity, gpuAllocatable float64
		if gpuCap, ok := node.Status.Capacity[corev1.ResourceName("nvidia.com/gpu")]; ok {
			gpuCapacity = float64(gpuCap.Value())
		}
		if gpuAlloc, ok := node.Status.Allocatable[corev1.ResourceName("nvidia.com/gpu")]; ok {
			gpuAllocatable = float64(gpuAlloc.Value())
		}
		gpuModel := node.Labels["nvidia.com/gpu.product"]
		gpuCountFromLabel := 0
		if v, ok := node.Labels["nvidia.com/gpu.count"]; ok {
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				gpuCountFromLabel = n
			}
		}
		if gpuCountFromLabel > 0 {
			gpuCapacity = float64(gpuCountFromLabel)
			if gpuAllocatable == 0 {
				gpuAllocatable = gpuCapacity
			}
			if float64(gpuCountFromLabel) != gpuAllocatable {
				c.debugLog("Node %s: nvidia.com/gpu.count label=%d differs from allocatable=%.0f (using label)\n",
					node.Name, gpuCountFromLabel, gpuAllocatable)
			}
		}

		// Extract GPU memory (MiB). nvidia.com/gpu.memory is per-GPU MiB, so
		// node total = per-GPU x count. Fallback: nvidia.com/gpumem capacity
		// (HAMi registers the node total as an extended resource).
		var gpuMemPer, gpuMemTotalMiB float64
		if v, ok := node.Labels["nvidia.com/gpu.memory"]; ok {
			if per, err := strconv.ParseFloat(v, 64); err == nil && per > 0 {
				gpuMemPer = per
			}
		}
		if gpuMemPer > 0 {
			gpuMemTotalMiB = gpuMemPer * float64(int(gpuCapacity))
		}
		// The nvidia.com/gpumem extended resource on the node means the HAMi
		// device plugin is present (it registers the node's total GPU memory).
		hamiNodeResource := false
		if gpumem, ok := node.Status.Capacity[corev1.ResourceName("nvidia.com/gpumem")]; ok && !gpumem.IsZero() {
			hamiNodeResource = true
			if gpuMemTotalMiB == 0 {
				gpuMemTotalMiB = float64(gpumem.Value())
			}
		} else if gpumem, ok := node.Status.Allocatable[corev1.ResourceName("nvidia.com/gpumem")]; ok && !gpumem.IsZero() {
			hamiNodeResource = true
			if gpuMemTotalMiB == 0 {
				gpuMemTotalMiB = float64(gpumem.Value())
			}
		}

		// Get pods on this node once to calculate usage
		// Initialize usage counters for this node (reset for each node)
		cpuUsed := 0.0
		memUsed := 0.0
		gpuUsed := 0.0

		// Create a per-node context with its own timeout (10 seconds per node)
		// This prevents one slow node from blocking others, while still allowing retries
		nodeCtx, nodeCancel := context.WithTimeout(ctx, 10*time.Second)
		pods, err := c.fetchPodsForNodeWithRetry(nodeCtx, node.Name, 3)
		nodeCancel()

		if err != nil {
			// Log error but continue with empty pod list
			if nodeCtx.Err() == context.DeadlineExceeded {
				fmt.Printf("Warning: Timeout fetching pods for node %s after retries (10s per-node timeout)\n", node.Name)
			} else if ctx.Err() == context.DeadlineExceeded {
				fmt.Printf("Warning: Overall timeout exceeded while fetching pods for node %s\n", node.Name)
			} else {
				fmt.Printf("Warning: Error fetching pods for node %s after retries: %v\n", node.Name, err)
			}
			pods = &corev1.PodList{Items: []corev1.Pod{}}
			nodeInfo.PodsUnknown = true
		} else if len(pods.Items) > 20 {
			c.debugLog("Debug: Node %s has %d pods\n", node.Name, len(pods.Items))
		}

		// Process pods if we have any
		// Following eks-node-viewer approach: only count scheduled pod resource requests (not limits, not init containers)
		// pods is guaranteed to be non-nil after error handling above
		podCount := 0
		podNames := make([]string, 0)
		gpuPods := 0
		gpuMemUsed := 0.0
		hamiPodSignal := false
		gpuMemPerGPU := 0.0
		if gpuMemTotalMiB > 0 && gpuCapacity > 0 {
			gpuMemPerGPU = gpuMemTotalMiB / gpuCapacity
		}
		if len(pods.Items) > 0 {
			for i := range pods.Items {
				pod := &pods.Items[i] // Use pointer to avoid copying pod struct
				// Skip pods that are being terminated
				if pod.DeletionTimestamp != nil {
					continue
				}

				// Skip pods in terminal states (Succeeded, Failed) as they're not scheduled
				if pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed {
					continue
				}

				// Only count pods that are actually scheduled (have a node assigned)
				// This matches eks-node-viewer's approach of showing "scheduled pod resource requests"
				if pod.Spec.NodeName == "" {
					continue // Pod not yet scheduled
				}

				// Count this pod (it's scheduled and not in terminal state)
				podCount++
				// Store pod name in namespace/name format
				podNames = append(podNames, fmt.Sprintf("%s/%s", pod.Namespace, pod.Name))

				cpuBefore, memBefore := cpuUsed, memUsed
				var podGPUCount, podGPUMemMiB float64
				podHamiSignal := len(pod.Annotations[hamiVGPUDevicesAnnotation]) > 0

				// Process only regular containers (exclude init containers per eks-node-viewer)
				// Init containers are transient and don't contribute to steady-state resource usage
				for j := range pod.Spec.Containers {
					container := &pod.Spec.Containers[j] // Use pointer to avoid copying container struct
					// Only use resource requests (not limits) - this matches eks-node-viewer exactly
					// eks-node-viewer displays "scheduled pod resource requests vs allocatable capacity"
					if cpuReq := container.Resources.Requests[corev1.ResourceCPU]; !cpuReq.IsZero() {
						cpuUsed += float64(cpuReq.MilliValue()) / 1000.0
					}

					if memReq := container.Resources.Requests[corev1.ResourceMemory]; !memReq.IsZero() {
						memUsed += float64(memReq.Value()) / (1024.0 * 1024.0 * 1024.0)
					}

					if gpuReq := container.Resources.Requests[corev1.ResourceName("nvidia.com/gpu")]; !gpuReq.IsZero() {
						podGPUCount += float64(gpuReq.Value())
					}

					// HAMi: explicit GPU memory request (MiB) for vGPU partitions
					if gpumemReq := container.Resources.Requests[corev1.ResourceName("nvidia.com/gpumem")]; !gpumemReq.IsZero() {
						podGPUMemMiB += float64(gpumemReq.Value())
						podHamiSignal = true
					}

					if gpumemLim := container.Resources.Limits[corev1.ResourceName("nvidia.com/gpumem")]; !gpumemLim.IsZero() {
						podHamiSignal = true
					}
				}

				nodeInfo.Pods.add(pod, cpuUsed-cpuBefore, memUsed-memBefore)

				if podGPUCount > 0 {
					gpuPods++
				}
				hamiPodSignal = hamiPodSignal || podHamiSignal
				gpuUsed += podGPUCount

				// Resolve the pod's GPU memory claim:
				//  1. hami.io/vgpu-devices-allocated annotation (actual placement, authoritative)
				//  2. explicit nvidia.com/gpumem request (HAMi vGPU)
				//  3. whole-GPU claim: nvidia.com/gpu x per-GPU memory
				//  4. unknown (0) when per-GPU memory is not reported
				if actual := hamiDeviceMemoryMiB(pod); actual > 0 {
					podGPUMemMiB = actual
				} else if podGPUMemMiB == 0 && podGPUCount > 0 && gpuMemPerGPU > 0 {
					podGPUMemMiB = podGPUCount * gpuMemPerGPU
				}
				gpuMemUsed += podGPUMemMiB
			}
		}

		// Explicitly clear pods reference to help GC (pods can be large)
		// This is important for large clusters where pods.Items can be large
		pods = nil

		// Always set CPU usage info if we have allocatable (even if usage is 0)
		if cpuAllocatable > 0 {
			cpuPercent := (cpuUsed / cpuAllocatable) * 100
			if cpuPercent > 100 {
				cpuPercent = 100
			}

			nodeInfo.CPUUsage = &NodeUsage{
				Used:        cpuUsed,
				Capacity:    cpuCapacity,
				Allocatable: cpuAllocatable,
				Percent:     cpuPercent,
			}
		}

		// Always set Memory usage info if we have allocatable (even if usage is 0)
		if memAllocatable > 0 {
			memPercent := (memUsed / memAllocatable) * 100
			if memPercent > 100 {
				memPercent = 100
			}

			nodeInfo.MemoryUsage = &NodeUsage{
				Used:        memUsed,
				Capacity:    memCapacity,
				Allocatable: memAllocatable,
				Percent:     memPercent,
			}
		}

		// Populate GPU fields (allocation-based). Count prefers the node label
		// over Status.Capacity; memory comes from labels or the gpumem resource.
		if gpuCapacity > 0 || gpuAllocatable > 0 {
			nodeInfo.GPUCapacity = gpuCapacity
			nodeInfo.GPUAllocated = gpuUsed
			nodeInfo.GPUModel = gpuModel
			nodeInfo.GPUMemTotalMiB = gpuMemTotalMiB
			nodeInfo.GPUMemAllocatedMiB = gpuMemUsed
		}
		nodeInfo.GPUPods = gpuPods
		nodeInfo.HamiDetected = hamiNodeResource || hamiPodSignal

		// Set pod count and pod names (already calculated in the loop above)
		nodeInfo.PodCount = podCount
		nodeInfo.PodNames = podNames

		// Add node creation time
		if !node.CreationTimestamp.IsZero() {
			nodeInfo.CreationTime = node.CreationTimestamp.Format(time.RFC3339)
		}

		nodeInfos = append(nodeInfos, nodeInfo)
	}

	return nodeInfos, nil
}

// GetNodesByNodePool gets node names that belong to a specific NodePool
func (c *Client) GetNodesByNodePool(ctx context.Context, nodePoolName string) ([]string, error) {
	labelSelector := fmt.Sprintf("karpenter.sh/nodepool=%s", nodePoolName)
	nodes, err := c.clientset.CoreV1().Nodes().List(ctx, metav1.ListOptions{
		LabelSelector: labelSelector,
	})
	if err != nil {
		return nil, err
	}

	var nodeNames []string
	for _, node := range nodes.Items {
		nodeNames = append(nodeNames, node.Name)
	}
	return nodeNames, nil
}

// PodInfo represents a pod running on a node
type PodInfo struct {
	Name             string       `json:"name"`
	Namespace        string       `json:"namespace"`
	NodeName         string       `json:"nodeName"`
	WorkloadName     string       `json:"workloadName"`                 // Extracted workload name (e.g., "myapp" from "myapp-abc123")
	WorkloadType     string       `json:"workloadType"`                 // deployment, statefulset, daemonset, pod
	Phase            string       `json:"phase,omitempty"`              // Pod phase (Pending, Running, Succeeded, Failed, Unknown)
	Status           string       `json:"status,omitempty"`             // Pod status
	Requests         ResourceInfo `json:"requests,omitempty"`           // Pod resource requests
	Limits           ResourceInfo `json:"limits,omitempty"`             // Pod resource limits
	QOSClass         string       `json:"qosClass,omitempty"`           // QoS class (Guaranteed, Burstable, BestEffort)
	GPURequested     float64      `json:"gpuRequested,omitempty"`       // nvidia.com/gpu requested across containers
	GPUMemRequestMiB float64      `json:"gpuMemRequestedMiB,omitempty"` // nvidia.com/gpumem requested across containers (MiB, HAMi vGPU)
	GPUDevices       []GPUDevice  `json:"gpuDevices,omitempty"`         // Devices actually allocated per hami.io/vgpu-devices-allocated
	// NodeSelector is the labels the pod asks of its node.
	NodeSelector map[string]string `json:"-"`
	// HostNetwork is set for a pod on the network of its node.
	HostNetwork bool `json:"-"`
}

// GPUDeviceMemoryMiB returns the total GPU memory (MiB) actually allocated to the
// pod per its parsed hami.io/vgpu-devices-allocated devices, or 0 when absent.
func (p PodInfo) GPUDeviceMemoryMiB() float64 {
	var total float64
	for _, d := range p.GPUDevices {
		total += float64(d.MemoryMiB)
	}
	return total
}

// GetPodsOnNodes gets all pods running on the specified nodes, with resource
// requests, limits, QoS and GPU placement populated (required for topology,
// cost and serving views).
//
// It lists pods once and groups them by node. Field selectors only accept a
// single spec.nodeName, so asking per node meant one cluster-wide list per
// node: N full pod lists for an N-node topology.
func (c *Client) GetPodsOnNodes(ctx context.Context, nodeNames map[string]bool) ([]PodInfo, error) {
	if len(nodeNames) == 0 {
		return nil, nil
	}
	names := make([]string, 0, len(nodeNames))
	for nodeName := range nodeNames {
		names = append(names, nodeName)
	}
	byNode, err := c.getPodsOnNodes(ctx, names)
	if err != nil {
		return nil, err
	}

	var allPods []PodInfo
	for _, nodeName := range names {
		if np := byNode[nodeName]; np != nil {
			allPods = append(allPods, np.infos...)
		}
	}
	return allPods, nil
}

// errNoNodePools means the API server answered and knows no NodePool resource.
var errNoNodePools = errors.New("nodepools resource not found in karpenter.sh API")

// discoverNodePoolResource discovers the NodePool resource using API discovery.
// The error is errNoNodePools only when every version was answered.
func (c *Client) discoverNodePoolResource(ctx context.Context) (schema.GroupVersionResource, error) {
	// Try different API versions
	versions := []string{"karpenter.sh/v1", "karpenter.sh/v1beta1", "karpenter.sh/v1alpha1"}

	var unanswered error
	for _, groupVersion := range versions {
		apiResourceList, err := c.discoveryClient.ServerResourcesForGroupVersion(groupVersion)
		if err != nil {
			if !IsNotFound(err) {
				unanswered = err
			}
			continue
		}

		// Find nodepools resource (can be plural or singular)
		for _, resource := range apiResourceList.APIResources {
			if resource.Name == "nodepools" || resource.Name == "nodepool" {
				// Parse group and version from groupVersion (e.g., "karpenter.sh/v1")
				parts := splitGroupVersion(groupVersion)
				return schema.GroupVersionResource{
					Group:    parts[0],
					Version:  parts[1],
					Resource: resource.Name,
				}, nil
			}
		}
	}

	if unanswered != nil {
		return schema.GroupVersionResource{}, unanswered
	}
	return schema.GroupVersionResource{}, errNoNodePools
}

// karpenterRetry is how long to wait before asking again after an attempt
// that got no answer.
const karpenterRetry = 30 * time.Second

// HasKarpenter reports whether the cluster has the Karpenter NodePool resource
// registered. An answer is kept for the client's lifetime because Karpenter
// does not appear or disappear at runtime. No answer (a slow or unreachable
// API server) is not one: it is asked again later.
func (c *Client) HasKarpenter(ctx context.Context) bool {
	if c.discoveryClient == nil {
		return false
	}
	c.karpenterMu.Lock()
	defer c.karpenterMu.Unlock()
	if c.karpenterKnown || time.Since(c.karpenterTriedAt) < karpenterRetry {
		return c.karpenterDetected
	}
	_, err := c.discoverNodePoolResource(ctx)
	c.karpenterDetected = err == nil
	c.karpenterKnown = err == nil || errors.Is(err, errNoNodePools)
	c.karpenterTriedAt = time.Now()
	return c.karpenterDetected
}

// KarpenterChecked reports whether the cluster has answered HasKarpenter.
func (c *Client) KarpenterChecked() bool {
	c.karpenterMu.Lock()
	defer c.karpenterMu.Unlock()
	return c.karpenterKnown
}

// splitGroupVersion splits "group/version" into [group, version]
func splitGroupVersion(gv string) []string {
	parts := make([]string, 2)
	idx := len(gv) - 1
	for idx >= 0 && gv[idx] != '/' {
		idx--
	}
	if idx >= 0 {
		parts[0] = gv[:idx]
		parts[1] = gv[idx+1:]
	} else {
		parts[0] = gv
		parts[1] = ""
	}
	return parts
}

// GetNodePool gets a specific Karpenter NodePool by name
func (c *Client) GetNodePool(ctx context.Context, name string) (*NodePoolInfo, error) {
	// Discover the resource first
	gvr, err := c.discoverNodePoolResource(ctx)
	if err != nil {
		// Fallback to common versions
		gvr = schema.GroupVersionResource{
			Group:    "karpenter.sh",
			Version:  "v1",
			Resource: "nodepools",
		}
	}

	var item *unstructured.Unstructured
	var lastErr error
	versions := []string{gvr.Version, "v1", "v1beta1", "v1alpha1"}

	for _, version := range versions {
		gvr.Version = version
		item, err = c.dynamicClient.Resource(gvr).Get(ctx, name, metav1.GetOptions{})
		if err == nil {
			break
		}
		lastErr = err
	}

	if item == nil {
		return nil, fmt.Errorf("failed to get nodepool %s (tried versions: %v). Last error: %w", name, versions, lastErr)
	}

	return c.parseNodePool(item)
}

func (c *Client) parseNodePool(item *unstructured.Unstructured) (*NodePoolInfo, error) {
	np := &NodePoolInfo{
		Name:         item.GetName(),
		Labels:       item.GetLabels(),
		Requirements: make(map[string]string),
		Selector:     make(map[string]string),
	}

	// Extract spec
	spec, found, err := unstructured.NestedMap(item.Object, "spec")
	if !found || err != nil {
		return nil, fmt.Errorf("failed to get spec: %w", err)
	}

	// Extract template (v1/v1beta1) or use spec directly (v1alpha1)
	template, found, _ := unstructured.NestedMap(spec, "template")
	if !found {
		// Try v1alpha1 structure (no template wrapper)
		template = spec
	}

	// Extract limits from spec (v1 has limits at spec level)
	limits, _, _ := unstructured.NestedMap(spec, "limits")
	if limits == nil {
		// Try template level
		limits, _, _ = unstructured.NestedMap(template, "limits")
	}
	if limits != nil {
		if cpu, ok := limits["cpu"].(string); ok {
			np.Requirements["cpu"] = cpu
		}
		if memory, ok := limits["memory"].(string); ok {
			np.Requirements["memory"] = memory
		}
	}

	// Extract requirements - v1 has them in spec.template.spec.requirements
	var requirements []interface{}
	var templateSpec map[string]interface{}

	// Try spec.template.spec.requirements first (v1 structure)
	if template != nil {
		templateSpec, _, _ = unstructured.NestedMap(template, "spec")
		if templateSpec != nil {
			requirements, _, _ = unstructured.NestedSlice(templateSpec, "requirements")
			np.RawRequirements = requirements
			np.RequirementsPath = "spec.template.spec.requirements"
		}
	}

	// Fallback to template.requirements (v1beta1/v1alpha1)
	if requirements == nil && template != nil {
		requirements, _, _ = unstructured.NestedSlice(template, "requirements")
	}

	// Fallback to spec.requirements (v1alpha1)
	if requirements == nil {
		requirements, _, _ = unstructured.NestedSlice(spec, "requirements")
	}
	// Range over requirements (safe even if nil - will just not iterate)
	for _, req := range requirements {
		if reqMap, ok := req.(map[string]interface{}); ok {
			key, _ := reqMap["key"].(string)
			operator, _ := reqMap["operator"].(string)
			values, _ := reqMap["values"].([]interface{})

			if operator == "In" && len(values) > 0 {
				if val, ok := values[0].(string); ok {
					switch key {
					case "karpenter.k8s.aws/instance-family":
						// Instance family
					case "karpenter.sh/capacity-type":
						np.CapacityType = val
					case "kubernetes.io/arch":
						np.Architecture = val
					case "karpenter.k8s.aws/instance-size":
						// Instance size
					default:
						np.Requirements[key] = val
					}
				}
			}
		}
	}

	// Extract instance types (v1/v1beta1/v1alpha1)
	// Try template.spec first (v1), then template (v1beta1), then spec (v1alpha1)
	if templateSpec != nil {
		if instanceTypes, _, _ := unstructured.NestedStringSlice(templateSpec, "instanceTypes"); len(instanceTypes) > 0 {
			np.InstanceTypes = instanceTypes
		}
	}
	if len(np.InstanceTypes) == 0 && template != nil {
		if instanceTypes, _, _ := unstructured.NestedStringSlice(template, "instanceTypes"); len(instanceTypes) > 0 {
			np.InstanceTypes = instanceTypes
		}
	}
	if len(np.InstanceTypes) == 0 {
		if instanceTypes, _, _ := unstructured.NestedStringSlice(spec, "instanceTypes"); len(instanceTypes) > 0 {
			np.InstanceTypes = instanceTypes
		}
	}

	// Extract constraints (v1alpha1 only)
	if constraints, _, _ := unstructured.NestedMap(spec, "constraints"); constraints != nil {
		if instanceTypes, _, _ := unstructured.NestedStringSlice(constraints, "instanceTypes"); len(instanceTypes) > 0 {
			np.InstanceTypes = instanceTypes
		}
	}

	// Extract disruption (for min/max)
	disruption, _, _ := unstructured.NestedMap(spec, "disruption")
	if disruption != nil {
		if min, ok := disruption["consolidationPolicy"].(string); ok && min == "WhenEmpty" {
			np.MinSize = 0
		}
	}

	// Extract selector/labels from spec (NodePools can have selectors to match workloads)
	// In Karpenter, workloads match NodePools via nodeSelector or nodeAffinity
	// We'll extract any selector information from the NodePool spec
	if templateSpec != nil {
		if selector, _, _ := unstructured.NestedMap(templateSpec, "nodeSelector"); selector != nil {
			for k, v := range selector {
				if val, ok := v.(string); ok {
					np.Selector[k] = val
				}
			}
		}
	}

	// Also check for labels in template metadata
	if template != nil {
		if templateMetadata, _, _ := unstructured.NestedMap(template, "metadata"); templateMetadata != nil {
			if labels, _, _ := unstructured.NestedStringMap(templateMetadata, "labels"); labels != nil {
				// Merge labels into selector (workloads match via nodeSelector)
				for k, v := range labels {
					np.Selector[k] = v
				}
			}
		}
	}

	// Extract taints from template.spec.taints (v1) or spec.taints (v1alpha1)
	var taints []interface{}
	if templateSpec != nil {
		taints, _, _ = unstructured.NestedSlice(templateSpec, "taints")
	}
	if taints == nil && template != nil {
		taints, _, _ = unstructured.NestedSlice(template, "taints")
	}
	if taints == nil {
		taints, _, _ = unstructured.NestedSlice(spec, "taints")
	}

	// Parse taints
	np.Taints = []Taint{}
	for _, taintInterface := range taints {
		if taintMap, ok := taintInterface.(map[string]interface{}); ok {
			taint := Taint{}
			if key, ok := taintMap["key"].(string); ok {
				taint.Key = key
			}
			if value, ok := taintMap["value"].(string); ok {
				taint.Value = value
			}
			if effect, ok := taintMap["effect"].(string); ok {
				taint.Effect = effect
			}
			if taint.Key != "" {
				np.Taints = append(np.Taints, taint)
			}
		}
	}

	// Set defaults
	if np.CapacityType == "" {
		np.CapacityType = "spot" // Default for Karpenter
	}
	if np.Architecture == "" {
		np.Architecture = "amd64" // Default
	}

	// Estimate cost per instance type (will be multiplied by node count later)
	np.EstimatedCost = c.estimateNodePoolCost(np.InstanceTypes, np.CapacityType)

	return np, nil
}

func (c *Client) estimateNodePoolCost(instanceTypes []string, capacityType string) float64 {
	// Rough cost estimates (same as recommender)
	costMap := map[string]float64{
		"t3.medium":    0.0416,
		"t3.large":     0.0832,
		"m6i.large":    0.096,
		"m6i.xlarge":   0.192,
		"m6i.2xlarge":  0.384,
		"m6a.large":    0.0864,
		"m6a.xlarge":   0.1728,
		"c6i.xlarge":   0.17,
		"c6i.2xlarge":  0.34,
		"c6i.4xlarge":  0.68,
		"c6a.xlarge":   0.153,
		"c6a.2xlarge":  0.306,
		"r6i.large":    0.126,
		"r6i.xlarge":   0.252,
		"r6i.2xlarge":  0.504,
		"r6a.large":    0.1134,
		"r6a.xlarge":   0.2268,
		"g4dn.xlarge":  0.526,
		"g4dn.2xlarge": 0.752,
		"g5.xlarge":    1.006,
		"g5.2xlarge":   1.212,
	}

	var avgCost float64
	for _, it := range instanceTypes {
		if cost, ok := costMap[it]; ok {
			avgCost += cost
		} else {
			// Estimate based on instance family
			avgCost += 0.2 // Default estimate
		}
	}
	if len(instanceTypes) > 0 {
		avgCost /= float64(len(instanceTypes))
	}

	// Spot instances are cheaper than on-demand; use the shared conservative estimate
	if capacityType == "spot" {
		avgCost *= awspricing.SpotDiscountFactor
	}

	return avgCost
}

// PDBBlockingInfo represents detailed information about a PDB that's blocking pod eviction
type PDBBlockingInfo struct {
	PDBName            string   `json:"pdbName"`                  // namespace/name format
	Namespace          string   `json:"namespace"`                // PDB namespace
	Name               string   `json:"name"`                     // PDB name
	BlockingPods       []string `json:"blockingPods"`             // Pods blocked by this PDB (namespace/name format)
	MinAvailable       string   `json:"minAvailable,omitempty"`   // minAvailable value if set (can be int or percentage string)
	MaxUnavailable     string   `json:"maxUnavailable,omitempty"` // maxUnavailable value if set (can be int or percentage string)
	CurrentHealthy     int32    `json:"currentHealthy"`           // Current healthy pods
	DesiredHealthy     int32    `json:"desiredHealthy"`           // Desired healthy pods
	DisruptionsAllowed int32    `json:"disruptionsAllowed"`       // Current disruptions allowed (0 = blocking)
}

// NodeDisruptionInfo represents information about a node disruption event
type NodeDisruptionInfo struct {
	NodeName           string            `json:"nodeName"`
	NodePool           string            `json:"nodePool"`
	InstanceType       string            `json:"instanceType"`
	CapacityType       string            `json:"capacityType,omitempty"` // spot or on-demand (karpenter.sh/capacity-type)
	Reason             string            `json:"reason"`                 // consolidation, expiration, drift, etc.
	Message            string            `json:"message"`                // Event message
	FirstSeen          string            `json:"firstSeen"`              // RFC3339 timestamp
	LastSeen           string            `json:"lastSeen"`               // RFC3339 timestamp
	EventCount         int               `json:"eventCount"`             // Number of events for this disruption
	AffectedPods       []PodInfo         `json:"affectedPods,omitempty"` // Pods that were on this node
	Labels             map[string]string `json:"labels,omitempty"`
	Annotations        map[string]string `json:"annotations,omitempty"`        // Node annotations (includes Karpenter disruption reasons)
	IsBlocked          bool              `json:"isBlocked"`                    // True if node deletion is blocked
	BlockingReason     string            `json:"blockingReason,omitempty"`     // Why it's blocked (PDB, etc.)
	BlockingPods       []string          `json:"blockingPods,omitempty"`       // Pods that are blocking eviction
	BlockingPDBs       []string          `json:"blockingPDBs,omitempty"`       // PDBs that are blocking (deprecated, use BlockingPDBDetails)
	BlockingPDBDetails []PDBBlockingInfo `json:"blockingPDBDetails,omitempty"` // Detailed PDB blocking information
	NodeStillExists    bool              `json:"nodeStillExists"`              // True if node still exists (might be blocked)
	CostPerHour        *float64          `json:"costPerHour,omitempty"`        // Estimated hourly cost while the node exists (nil = unknown)
	CostSource         string            `json:"costSource,omitempty"`         // Pricing source for CostPerHour
	// Enhanced node information from Kubernetes API
	NodeConditions      []NodeCondition `json:"nodeConditions,omitempty"`      // Node conditions (Ready, MemoryPressure, etc.)
	ResourceCapacity    ResourceInfo    `json:"resourceCapacity,omitempty"`    // Node resource capacity
	ResourceAllocatable ResourceInfo    `json:"resourceAllocatable,omitempty"` // Node allocatable resources
	CreationTime        string          `json:"creationTime,omitempty"`        // When node was created
	DeletionTime        string          `json:"deletionTime,omitempty"`        // When node was marked for deletion
}

// NodeCondition represents a node condition
type NodeCondition struct {
	Type    string `json:"type"`
	Status  string `json:"status"`
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
}

// ResourceInfo represents CPU and memory resources
type ResourceInfo struct {
	CPU    string `json:"cpu,omitempty"`
	Memory string `json:"memory,omitempty"`
}

// GetNodeDisruptions retrieves current/live node disruptions based on node state
// This checks nodes that are currently marked for deletion or disruption, not historical events
// It specifically looks for FailedDraining events to identify blocked disruptions
func (c *Client) GetNodeDisruptions(ctx context.Context, sinceHours int) ([]NodeDisruptionInfo, error) {
	var disruptions []NodeDisruptionInfo
	now := time.Now()

	// Collect the set of live nodes to analyze: nodes with FailedDraining
	// events and nodes marked for deletion.
	type liveDisruption struct {
		node    *corev1.Node
		reason  string
		message string
	}
	liveDisruptions := make(map[string]*liveDisruption)

	// First, query for FailedDraining events - these indicate nodes that Karpenter tried to drain but failed
	// This is equivalent to: kubectl get events -A --field-selector reason=FailedDraining
	failedDrainingEvents, err := c.clientset.CoreV1().Events("").List(ctx, metav1.ListOptions{
		FieldSelector: "reason=FailedDraining,involvedObject.kind=Node",
	})
	failedDrainingEventsByNode := make(map[string][]corev1.Event)
	if err == nil {
		for _, event := range failedDrainingEvents.Items {
			if nodeName := event.InvolvedObject.Name; nodeName != "" {
				failedDrainingEventsByNode[nodeName] = append(failedDrainingEventsByNode[nodeName], event)
			}
		}
		for nodeName, events := range failedDrainingEventsByNode {
			node, err := c.clientset.CoreV1().Nodes().Get(ctx, nodeName, metav1.GetOptions{})
			if err != nil {
				// Node might have been deleted, skip
				continue
			}
			// Most recent event wins for the timestamps/message.
			sort.Slice(events, func(i, j int) bool {
				return events[i].LastTimestamp.After(events[j].LastTimestamp.Time)
			})
			latest := events[0]

			// Determine reason from Karpenter annotations or event
			reason := "FailedDraining"
			if disruptionReason, ok := node.Annotations["karpenter.sh/disruption"]; ok {
				reason = disruptionReason
			} else if disruptionReason, ok := node.Annotations["karpenter.sh/disruption-reason"]; ok {
				reason = disruptionReason
			}
			liveDisruptions[nodeName] = &liveDisruption{
				node:    node,
				reason:  reason,
				message: latest.Message,
			}
		}
	}

	// Also check nodes marked for deletion (even if they don't have FailedDraining events yet)
	nodes, err := c.clientset.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("failed to list nodes: %w", err)
	}

	// Check each node for disruption state
	for _, node := range nodes.Items {
		_, fromEvent := liveDisruptions[node.Name]

		// Node marked for deletion is always a disruption
		if node.DeletionTimestamp == nil && !fromEvent {
			continue
		}

		// Skip nodes already captured from FailedDraining events (they win)
		if _, exists := liveDisruptions[node.Name]; exists && node.DeletionTimestamp == nil {
			continue
		}

		// Only track Karpenter nodes (or nodes with an instance-type label) for
		// plain deletion-marked nodes; FailedDraining nodes are always Karpenter.
		if node.DeletionTimestamp != nil && !fromEvent &&
			node.Labels["karpenter.sh/nodepool"] == "" &&
			node.Labels["node.kubernetes.io/instance-type"] == "" {
			continue
		}

		// Determine reason from Karpenter annotations
		reason := "Terminating"
		message := fmt.Sprintf("Node marked for deletion at %s", node.DeletionTimestamp.Format(time.RFC3339))
		if disruptionReason, ok := node.Annotations["karpenter.sh/disruption"]; ok {
			reason = disruptionReason
		} else if disruptionReason, ok := node.Annotations["karpenter.sh/disruption-reason"]; ok {
			reason = disruptionReason
		}

		// If this node has a FailedDraining event, that reason is more specific
		if existing, exists := liveDisruptions[node.Name]; exists {
			reason = existing.reason
		}
		liveDisruptions[node.Name] = &liveDisruption{node: &node, reason: reason, message: message}
	}

	// One batched pod fetch for all target nodes instead of one call per node.
	podsByNode := make(map[string]*nodePods)
	if len(liveDisruptions) > 0 {
		nodeNames := make([]string, 0, len(liveDisruptions))
		for name := range liveDisruptions {
			nodeNames = append(nodeNames, name)
		}
		if fetched, err := c.getPodsOnNodes(ctx, nodeNames); err == nil {
			podsByNode = fetched
		}
	}
	pdbs, err := c.clientset.PolicyV1().PodDisruptionBudgets("").List(ctx, metav1.ListOptions{})
	if err != nil {
		// PDB API might not be available; disruption info without PDB detail is still useful.
		pdbs = &policyv1.PodDisruptionBudgetList{}
	}

	// Build the disruption entries.
	for _, ld := range liveDisruptions {
		node := ld.node
		nodePool := node.Labels["karpenter.sh/nodepool"]
		instanceType := node.Labels["node.kubernetes.io/instance-type"]

		// Extract node conditions
		var nodeConditions []NodeCondition
		for _, condition := range node.Status.Conditions {
			nodeConditions = append(nodeConditions, NodeCondition{
				Type:    string(condition.Type),
				Status:  string(condition.Status),
				Reason:  condition.Reason,
				Message: condition.Message,
			})
		}

		resourceCapacity := ResourceInfo{}
		resourceAllocatable := ResourceInfo{}
		if cpu, ok := node.Status.Capacity[corev1.ResourceCPU]; ok {
			resourceCapacity.CPU = cpu.String()
		}
		if memory, ok := node.Status.Capacity[corev1.ResourceMemory]; ok {
			resourceCapacity.Memory = memory.String()
		}
		if cpu, ok := node.Status.Allocatable[corev1.ResourceCPU]; ok {
			resourceAllocatable.CPU = cpu.String()
		}
		if memory, ok := node.Status.Allocatable[corev1.ResourceMemory]; ok {
			resourceAllocatable.Memory = memory.String()
		}

		deletionTime := ""
		firstSeen := node.CreationTimestamp.Format(time.RFC3339)
		lastSeen := node.CreationTimestamp.Format(time.RFC3339)
		eventCount := 0
		if node.DeletionTimestamp != nil {
			deletionTime = node.DeletionTimestamp.Format(time.RFC3339)
			firstSeen = deletionTime
			lastSeen = deletionTime
		}
		if events, ok := failedDrainingEventsByNode[node.Name]; ok {
			eventCount = len(events)
			var first, last time.Time
			for i, e := range events {
				if i == 0 {
					first = e.FirstTimestamp.Time
					last = e.LastTimestamp.Time
				} else {
					if e.FirstTimestamp.Time.Before(first) {
						first = e.FirstTimestamp.Time
					}
					if e.LastTimestamp.After(last) {
						last = e.LastTimestamp.Time
					}
				}
			}
			firstSeen = first.Format(time.RFC3339)
			lastSeen = last.Format(time.RFC3339)
		}

		isBlocked := eventCount > 0 || node.DeletionTimestamp != nil
		blockingReason := ""
		if eventCount > 0 {
			blockingReason = "Failed to drain node"
		} else if node.DeletionTimestamp != nil {
			blockingReason = "Node marked for deletion but still exists"
		}

		disruption := &NodeDisruptionInfo{
			NodeName:            node.Name,
			NodePool:            nodePool,
			InstanceType:        instanceType,
			CapacityType:        nodeCapacityType(node),
			Reason:              ld.reason,
			Message:             ld.message,
			FirstSeen:           firstSeen,
			LastSeen:            lastSeen,
			EventCount:          eventCount,
			Labels:              node.Labels,
			Annotations:         node.Annotations,
			NodeStillExists:     true,
			IsBlocked:           isBlocked,
			BlockingReason:      blockingReason,
			NodeConditions:      nodeConditions,
			ResourceCapacity:    resourceCapacity,
			ResourceAllocatable: resourceAllocatable,
			CreationTime:        node.CreationTimestamp.Format(time.RFC3339),
			DeletionTime:        deletionTime,
		}
		if np := podsByNode[node.Name]; np != nil {
			disruption.AffectedPods = np.infos
		}

		// Reuse the batched pod/PDB data (no per-node API fan-out).
		c.checkBlockingConstraints(disruption, podsByNode[node.Name], pdbs.Items)

		disruptions = append(disruptions, *disruption)
	}

	// Also check for recent Karpenter events to catch nodes that might have been disrupted
	// but are no longer in the cluster (already deleted)
	events, err := c.clientset.CoreV1().Events("").List(ctx, metav1.ListOptions{
		FieldSelector: "involvedObject.kind=Node",
	})
	if err == nil {
		// Calculate time window for events (to catch recently deleted nodes)
		sinceTime := metav1.NewTime(now.Add(-time.Duration(sinceHours) * time.Hour))

		// Track nodes we've already seen
		seenNodes := make(map[string]bool)
		for _, d := range disruptions {
			seenNodes[d.NodeName] = true
		}

		// Look for Karpenter disruption events for nodes we haven't seen yet.
		// Group by node so a node with several events yields one entry with a
		// real event count.
		eventsByNode := make(map[string][]corev1.Event)
		for _, event := range events.Items {
			if event.FirstTimestamp.Before(&sinceTime) {
				continue
			}

			// Check if this is a Karpenter disruption event
			isKarpenterEvent := event.Source.Component == "karpenter" ||
				strings.Contains(event.Source.Component, "karpenter") ||
				strings.Contains(event.Reason, "Terminating") ||
				strings.Contains(event.Reason, "Disrupting") ||
				strings.Contains(event.Reason, "Consolidating")
			if !isKarpenterEvent {
				continue
			}

			nodeName := event.InvolvedObject.Name
			if nodeName == "" || seenNodes[nodeName] {
				continue
			}
			eventsByNode[nodeName] = append(eventsByNode[nodeName], event)
		}

		for nodeName, events := range eventsByNode {
			// Check if node still exists
			_, err := c.clientset.CoreV1().Nodes().Get(ctx, nodeName, metav1.GetOptions{})
			if err == nil {
				continue // Node exists - handled (or not) by the live pass
			}

			// Node was deleted - this is a completed disruption.
			sort.Slice(events, func(i, j int) bool {
				return events[i].LastTimestamp.After(events[j].LastTimestamp.Time)
			})
			latest := events[0]
			reason := latest.Reason
			message := latest.Message

			// Extract disruption reason from event message if available
			messageLower := strings.ToLower(message)
			if strings.Contains(messageLower, "consolidat") {
				reason = "Consolidation"
			} else if strings.Contains(messageLower, "expir") || strings.Contains(messageLower, "drift") {
				reason = "Expiration"
			} else if strings.Contains(messageLower, "terminat") || strings.Contains(messageLower, "delet") {
				reason = "Termination"
			}

			disruption := &NodeDisruptionInfo{
				NodeName:        nodeName,
				Reason:          reason,
				Message:         message,
				FirstSeen:       events[len(events)-1].FirstTimestamp.Format(time.RFC3339),
				LastSeen:        latest.LastTimestamp.Format(time.RFC3339),
				EventCount:      len(events),
				Labels:          make(map[string]string),
				Annotations:     make(map[string]string),
				NodeStillExists: false,
			}
			disruptions = append(disruptions, *disruption)
		}
	}

	// Sort: blocked disruptions first, then by deletion timestamp (most recent first)
	sort.Slice(disruptions, func(i, j int) bool {
		if disruptions[i].IsBlocked && !disruptions[j].IsBlocked {
			return true
		}
		if !disruptions[i].IsBlocked && disruptions[j].IsBlocked {
			return false
		}
		// Both blocked or both not blocked - sort by timestamp
		iTime := parseTime(disruptions[i].LastSeen)
		jTime := parseTime(disruptions[j].LastSeen)
		return iTime.After(jTime)
	})

	return disruptions, nil
}

// checkBlockingConstraints checks for PDBs and other constraints blocking node
// deletion. It operates on pre-fetched data (this node's pods and the
// cluster-wide PDB list) to avoid a per-node/per-pod API fan-out.
func (c *Client) checkBlockingConstraints(disruption *NodeDisruptionInfo, pods *nodePods, pdbs []policyv1.PodDisruptionBudget) {
	if pods == nil || len(pods.checks) == 0 {
		return
	}

	var blockingPDBs []string
	var blockingPods []string
	// Map to track detailed PDB blocking information: pdbKey -> PDBBlockingInfo
	pdbDetailsMap := make(map[string]*PDBBlockingInfo)

	// Precompute PDB selectors once (avoid re-parsing per pod).
	type pdbEntry struct {
		pdb      policyv1.PodDisruptionBudget
		selector labels.Selector
	}
	var pdbEntries []pdbEntry
	for _, pdb := range pdbs {
		selector, err := metav1.LabelSelectorAsSelector(pdb.Spec.Selector)
		if err != nil {
			continue
		}
		pdbEntries = append(pdbEntries, pdbEntry{pdb: pdb, selector: selector})
	}

	// Check each pod against PDBs
	for _, pod := range pods.checks {
		podKey := fmt.Sprintf("%s/%s", pod.namespace, pod.name)

		// Check if pod has eviction issues
		hasEvictionIssue := false
		for _, condition := range pod.conditions {
			if condition.Type == corev1.PodScheduled && condition.Status == corev1.ConditionFalse {
				if strings.Contains(condition.Reason, "Unschedulable") || strings.Contains(condition.Message, "disruption") {
					hasEvictionIssue = true
				}
			}
		}

		// Check if pod is protected by a PDB
		for _, entry := range pdbEntries {
			pdb := entry.pdb
			// A PDB only covers pods in its own namespace.
			if pdb.Namespace != pod.namespace {
				continue
			}
			if !entry.selector.Matches(labels.Set(pod.labels)) {
				continue
			}

			// Pod is protected by this PDB
			pdbKey := fmt.Sprintf("%s/%s", pdb.Namespace, pdb.Name)

			// Check if PDB would block eviction
			// A PDB blocks eviction when DisruptionsAllowed is 0 and we're at or below the desired healthy threshold
			isBlocking := pdb.Status.DisruptionsAllowed == 0 && pdb.Status.CurrentHealthy <= pdb.Status.DesiredHealthy

			if isBlocking {
				// Initialize PDB details if not already tracked
				if _, exists := pdbDetailsMap[pdbKey]; !exists {
					pdbDetails := &PDBBlockingInfo{
						PDBName:            pdbKey,
						Namespace:          pdb.Namespace,
						Name:               pdb.Name,
						BlockingPods:       []string{},
						CurrentHealthy:     pdb.Status.CurrentHealthy,
						DesiredHealthy:     pdb.Status.DesiredHealthy,
						DisruptionsAllowed: pdb.Status.DisruptionsAllowed,
					}

					// Extract minAvailable or maxUnavailable from spec
					// These can be either int values or percentage strings (e.g., "50%")
					if pdb.Spec.MinAvailable != nil {
						switch pdb.Spec.MinAvailable.Type {
						case intstr.Int:
							pdbDetails.MinAvailable = fmt.Sprintf("%d", pdb.Spec.MinAvailable.IntVal)
						case intstr.String:
							pdbDetails.MinAvailable = pdb.Spec.MinAvailable.StrVal
						}
					}
					if pdb.Spec.MaxUnavailable != nil {
						switch pdb.Spec.MaxUnavailable.Type {
						case intstr.Int:
							pdbDetails.MaxUnavailable = fmt.Sprintf("%d", pdb.Spec.MaxUnavailable.IntVal)
						case intstr.String:
							pdbDetails.MaxUnavailable = pdb.Spec.MaxUnavailable.StrVal
						}
					}

					pdbDetailsMap[pdbKey] = pdbDetails
					blockingPDBs = append(blockingPDBs, pdbKey)
				}

				// Add this pod to the PDB's blocking pods list
				if !contains(pdbDetailsMap[pdbKey].BlockingPods, podKey) {
					pdbDetailsMap[pdbKey].BlockingPods = append(pdbDetailsMap[pdbKey].BlockingPods, podKey)
				}

				if !contains(blockingPods, podKey) {
					blockingPods = append(blockingPods, podKey)
				}
				hasEvictionIssue = true
			}
		}

		// Check for other blocking conditions
		if pod.deleting {
			// Pod is stuck in termination
			hasEvictionIssue = true
		}

		if hasEvictionIssue && !contains(blockingPods, podKey) {
			blockingPods = append(blockingPods, podKey)
		}
	}

	// Convert map to slice for JSON serialization
	var blockingPDBDetails []PDBBlockingInfo
	for _, details := range pdbDetailsMap {
		blockingPDBDetails = append(blockingPDBDetails, *details)
	}

	if len(blockingPDBs) > 0 {
		disruption.BlockingPDBs = blockingPDBs
		disruption.BlockingPDBDetails = blockingPDBDetails
		disruption.BlockingReason = fmt.Sprintf("Blocked by %d PDB(s)", len(blockingPDBs))
		disruption.IsBlocked = true
	}

	if len(blockingPods) > 0 {
		disruption.BlockingPods = blockingPods
		if disruption.BlockingReason == "" {
			disruption.BlockingReason = fmt.Sprintf("Blocked by %d pod(s)", len(blockingPods))
		}
		disruption.IsBlocked = true
	}
}

// contains checks if a string slice contains a value
func contains(slice []string, value string) bool {
	for _, s := range slice {
		if s == value {
			return true
		}
	}
	return false
}

// podCheckInfo holds the full-pod fields needed for PDB/eviction checks
// without an extra API GET per pod.
type podCheckInfo struct {
	namespace  string
	name       string
	labels     map[string]string
	conditions []corev1.PodCondition
	deleting   bool // pod has a DeletionTimestamp
}

func podCheckInfoFromObject(pod *corev1.Pod) *podCheckInfo {
	return &podCheckInfo{
		namespace:  pod.Namespace,
		name:       pod.Name,
		labels:     pod.Labels,
		conditions: pod.Status.Conditions,
		deleting:   pod.DeletionTimestamp != nil,
	}
}

// cronJobRun is what a CronJob adds to its name for each Job: the minute it
// was due.
var cronJobRun = regexp.MustCompile(`-\d{8,}$`)

// podSuffix is what Kubernetes adds to a name it makes up: five characters of
// an alphabet without vowels and without 0, 1 and 3, so that it spells nothing.
var podSuffix = regexp.MustCompile(`-[bcdfghjklmnpqrstvwxz2456789]{5}$`)

// WithoutPodSuffix is a pod's name without what Kubernetes added to it.
func WithoutPodSuffix(name string) string { return podSuffix.ReplaceAllString(name, "") }

func knownOwner(kind string) bool {
	return kind == "ReplicaSet" || kind == "StatefulSet" || kind == "DaemonSet" || kind == "Job"
}

// WorkloadOf is the workload that a pod counts under, by its owner, and its
// type: empty when that is not one of Kubernetes' own.
func WorkloadOf(podName, ownerKind, ownerName string) (name, workloadType string) {
	switch ownerKind {
	case "ReplicaSet":
		// ReplicaSet name format: workloadname-randomstring
		if i := strings.LastIndex(ownerName, "-"); i >= 0 {
			return ownerName[:i], "deployment"
		}
		return ownerName, "deployment"
	case "StatefulSet":
		// StatefulSet pod name format: workloadname-ordinal
		if i := strings.LastIndex(podName, "-"); i >= 0 {
			return podName[:i], "statefulset"
		}
		return podName, "statefulset"
	case "DaemonSet":
		return ownerName, "daemonset"
	case "Job":
		return cronJobRun.ReplaceAllString(ownerName, ""), "job"
	case "", "Node": // the Node owns its static pods
		return podName, ""
	}
	// An operator runs the pods itself, as for a database cluster: its resource
	// is the workload. One that makes a resource for each pod, such as for the
	// runners of a CI, gives it the name of the pod: what they share is the rest.
	if ownerName == podName {
		return WithoutPodSuffix(podName), ""
	}
	return ownerName, ""
}

// buildPodInfoFromObject converts a full pod object into a PodInfo.
func buildPodInfoFromObject(pod *corev1.Pod) (*PodInfo, *podCheckInfo) {
	// Always use the actual pod name - this is critical
	podName := pod.Name
	if podName == "" {
		return nil, nil
	}

	workloadName := podName // Default to pod name
	workloadType := ""
	for _, owner := range pod.OwnerReferences {
		if knownOwner(owner.Kind) || owner.Controller != nil && *owner.Controller && owner.Kind != "Node" {
			workloadName, workloadType = WorkloadOf(podName, owner.Kind, owner.Name)
			break
		}
	}

	// If no owner reference, it's a standalone pod
	if workloadType == "" {
		workloadType = "pod"
	}

	// Ensure namespace is set
	namespace := pod.Namespace
	if namespace == "" {
		namespace = "default"
	}

	// Extract pod phase and status
	phase := string(pod.Status.Phase)
	status := phase
	if len(pod.Status.ContainerStatuses) > 0 {
		// Get status from first container
		containerStatus := pod.Status.ContainerStatuses[0]
		if containerStatus.State.Waiting != nil {
			status = containerStatus.State.Waiting.Reason
		} else if containerStatus.State.Running != nil {
			status = "Running"
		} else if containerStatus.State.Terminated != nil {
			status = containerStatus.State.Terminated.Reason
		}
	}

	// Extract resource requests and limits
	requests := ResourceInfo{}
	limits := ResourceInfo{}
	var cpuRequest, memoryRequest, cpuLimit, memoryLimit resource.Quantity
	var gpuRequested, gpuMemRequestedMiB float64

	for _, container := range pod.Spec.Containers {
		if container.Resources.Requests != nil {
			if cpu, ok := container.Resources.Requests[corev1.ResourceCPU]; ok {
				cpuRequest.Add(cpu)
			}
			if mem, ok := container.Resources.Requests[corev1.ResourceMemory]; ok {
				memoryRequest.Add(mem)
			}
			if gpu, ok := container.Resources.Requests[corev1.ResourceName("nvidia.com/gpu")]; ok && !gpu.IsZero() {
				gpuRequested += float64(gpu.Value())
			}
			if gpumem, ok := container.Resources.Requests[corev1.ResourceName("nvidia.com/gpumem")]; ok && !gpumem.IsZero() {
				gpuMemRequestedMiB += float64(gpumem.Value())
			}
		}
		if container.Resources.Limits != nil {
			if cpu, ok := container.Resources.Limits[corev1.ResourceCPU]; ok {
				cpuLimit.Add(cpu)
			}
			if mem, ok := container.Resources.Limits[corev1.ResourceMemory]; ok {
				memoryLimit.Add(mem)
			}
		}
	}

	if !cpuRequest.IsZero() {
		requests.CPU = cpuRequest.String()
	}
	if !memoryRequest.IsZero() {
		requests.Memory = memoryRequest.String()
	}
	if !cpuLimit.IsZero() {
		limits.CPU = cpuLimit.String()
	}
	if !memoryLimit.IsZero() {
		limits.Memory = memoryLimit.String()
	}

	// Determine QoS class
	qosClass := "BestEffort"
	hasRequests := !cpuRequest.IsZero() || !memoryRequest.IsZero()
	hasLimits := !cpuLimit.IsZero() || !memoryLimit.IsZero()

	if hasRequests && hasLimits {
		// Check if requests == limits for all resources
		cpuEqual := cpuRequest.Equal(cpuLimit) || (cpuRequest.IsZero() && cpuLimit.IsZero())
		memEqual := memoryRequest.Equal(memoryLimit) || (memoryRequest.IsZero() && memoryLimit.IsZero())
		if cpuEqual && memEqual {
			qosClass = "Guaranteed"
		} else {
			qosClass = "Burstable"
		}
	} else if hasRequests {
		qosClass = "Burstable"
	}

	podInfo := PodInfo{
		Name:             podName,
		Namespace:        namespace,
		NodeName:         pod.Spec.NodeName,
		WorkloadName:     workloadName,
		WorkloadType:     workloadType,
		Phase:            phase,
		Status:           status,
		Requests:         requests,
		Limits:           limits,
		QOSClass:         qosClass,
		GPURequested:     gpuRequested,
		GPUMemRequestMiB: gpuMemRequestedMiB,
		GPUDevices:       parseHamiVGPUDevices(pod.Annotations[hamiVGPUDevicesAnnotation]),
		NodeSelector:     pod.Spec.NodeSelector,
		HostNetwork:      pod.Spec.HostNetwork,
	}
	return &podInfo, podCheckInfoFromObject(pod)
}

// nodePods holds the display info and the PDB/eviction check data for one
// node, built in a single pass over the pod list.
type nodePods struct {
	infos  []PodInfo
	checks []*podCheckInfo
}

// getPodsOnNodes fetches pods for the given nodes in a single paginated API
// call (K8s field selectors only support a single spec.nodeName value, so the
// cluster-wide list is grouped by node in memory).
func (c *Client) getPodsOnNodes(ctx context.Context, nodeNames []string) (map[string]*nodePods, error) {
	targets := make(map[string]bool, len(nodeNames))
	for _, n := range nodeNames {
		targets[n] = true
	}

	out := make(map[string]*nodePods)
	pages := 0
	var continueToken string
	for {
		podList, err := c.clientset.CoreV1().Pods("").List(ctx, metav1.ListOptions{
			Limit:    5000,
			Continue: continueToken,
		})
		if err != nil {
			return nil, err
		}
		for i := range podList.Items {
			pod := &podList.Items[i]
			nodeName := pod.Spec.NodeName
			if nodeName == "" || !targets[nodeName] {
				continue
			}
			podInfo, check := buildPodInfoFromObject(pod)
			if podInfo == nil {
				continue
			}
			np := out[nodeName]
			if np == nil {
				np = &nodePods{}
				out[nodeName] = np
			}
			np.infos = append(np.infos, *podInfo)
			if check != nil {
				np.checks = append(np.checks, check)
			}
		}
		continueToken = podList.Continue
		if continueToken == "" {
			break
		}
		pages++
		if pages > 100 { // safety bound
			break
		}
	}
	return out, nil
}

// parseTime parses an RFC3339 timestamp string
func parseTime(timeStr string) time.Time {
	t, err := time.Parse(time.RFC3339, timeStr)
	if err != nil {
		return time.Time{}
	}
	return t
}

// GetRecentNodeDeletions gets information about nodes that were recently deleted
func (c *Client) GetRecentNodeDeletions(ctx context.Context, sinceHours int) ([]NodeDisruptionInfo, error) {
	// Get disruption events (which include node deletions)
	disruptions, err := c.GetNodeDisruptions(ctx, sinceHours)
	if err != nil {
		return nil, err
	}

	// Filter for actual deletions/terminations
	var deletions []NodeDisruptionInfo
	for _, disruption := range disruptions {
		// Check if this is a deletion event
		if strings.Contains(strings.ToLower(disruption.Reason), "terminat") ||
			strings.Contains(strings.ToLower(disruption.Reason), "delet") ||
			strings.Contains(strings.ToLower(disruption.Message), "terminat") ||
			strings.Contains(strings.ToLower(disruption.Message), "delet") ||
			strings.Contains(strings.ToLower(disruption.Message), "remov") {
			deletions = append(deletions, disruption)
		}
	}

	return deletions, nil
}

// LLMPodInfo identifies an LLM serving pod (vLLM/sglang) that can be probed
// for inference health metrics.
type LLMPodInfo struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	IP        string `json:"ip"`
	Port      int32  `json:"port"`
	Image     string `json:"image"`
	NodeName  string `json:"nodeName"`
	// GPUDevices are the physical GPU cards actually allocated to this pod,
	// parsed from the HAMi/KAI hami.io/vgpu-devices-allocated annotation.
	// Empty on standard whole-GPU pods (no HAMi annotation).
	GPUDevices []GPUDevice `json:"gpuDevices,omitempty"`
	// GPURequested is the number of nvidia.com/gpu the pod asks for (limits,
	// else requests, summed over containers). Under HAMi it counts vGPUs.
	GPURequested int `json:"gpuRequested,omitempty"`
	Readiness    `json:"-"`
}

// llmImageMarkers are substrings matched against a container image or command
// to detect LLM serving pods.
var llmImageMarkers = []string{"vllm", "sglang"}

// FindLLMPods lists, across all namespaces, running pods whose containers look
// like LLM servers (vLLM/sglang in the image or command). It returns the pod
// IP and the first container port (or 8000) so callers can probe
// http://<ip>:<port>.
func (c *Client) FindLLMPods(ctx context.Context) ([]LLMPodInfo, error) {
	pods, err := c.clientset.CoreV1().Pods("").List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("failed to list pods for LLM discovery: %w", err)
	}

	var out []LLMPodInfo
	for _, pod := range pods.Items {
		if pod.Status.Phase != corev1.PodRunning {
			continue
		}
		if pod.Status.PodIP == "" {
			continue
		}
		marker, port, image := detectLLMServing(&pod)
		if marker == "" {
			continue
		}
		out = append(out, LLMPodInfo{
			Namespace:    pod.Namespace,
			Name:         pod.Name,
			IP:           pod.Status.PodIP,
			Port:         port,
			Image:        image,
			NodeName:     pod.Spec.NodeName,
			GPUDevices:   parseHamiVGPUDevices(pod.Annotations[hamiVGPUDevicesAnnotation]),
			GPURequested: podGPURequest(&pod),
			Readiness:    readinessOf(&pod, image, time.Now()),
		})
	}
	return out, nil
}

// podGPURequest sums nvidia.com/gpu over the pod's containers, preferring
// limits (extended resources must set them) and falling back to requests.
func podGPURequest(pod *corev1.Pod) int {
	gpu := corev1.ResourceName("nvidia.com/gpu")
	total := 0
	for _, container := range pod.Spec.Containers {
		if q, ok := container.Resources.Limits[gpu]; ok && !q.IsZero() {
			total += int(q.Value())
		} else if q, ok := container.Resources.Requests[gpu]; ok && !q.IsZero() {
			total += int(q.Value())
		}
	}
	return total
}

// detectLLMServing returns (matchedMarker, port, image) for a pod that looks
// like an LLM server, or ("", 0, "") otherwise.
func detectLLMServing(pod *corev1.Pod) (string, int32, string) {
	var firstPort int32
	for _, container := range pod.Spec.Containers {
		if firstPort == 0 && len(container.Ports) > 0 {
			firstPort = container.Ports[0].ContainerPort
		}
		image := container.Image
		if match := matchLLMMarker(strings.ToLower(image)); match != "" {
			return match, portOrDefault(firstPort), image
		}
		// Also match command/args (e.g. entrypoint "vllm serve").
		cmd := strings.ToLower(strings.Join(append(container.Command, container.Args...), " "))
		if match := matchLLMMarker(cmd); match != "" {
			return match, portOrDefault(firstPort), image
		}
	}
	return "", 0, ""
}

func matchLLMMarker(lower string) string {
	for _, marker := range llmImageMarkers {
		if strings.Contains(lower, marker) {
			return marker
		}
	}
	return ""
}

func portOrDefault(port int32) int32 {
	return portOrDefaultWith(port, 8000)
}

// portOrDefaultWith returns port, or fallback when port is 0/unset.
func portOrDefaultWith(port, fallback int32) int32 {
	if port == 0 {
		return fallback
	}
	return port
}

// LiteLLMPodInfo identifies a LiteLLM AI-gateway proxy pod that can be scraped
// for gateway metrics (http://<ip>:<port>/metrics).
type LiteLLMPodInfo struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	IP        string `json:"ip"`
	Port      int32  `json:"port"`
	Image     string `json:"image"`
	NodeName  string `json:"nodeName"`
	Readiness `json:"-"`
}

// FindLiteLLMPods lists, across all namespaces, running pods that look like a
// LiteLLM proxy (image or command contains "litellm"). It returns the pod IP
// and the first container port (or 4000, LiteLLM's default) so callers can
// scrape http://<ip>:<port>/metrics.
func (c *Client) FindLiteLLMPods(ctx context.Context) ([]LiteLLMPodInfo, error) {
	pods, err := c.clientset.CoreV1().Pods("").List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("failed to list pods for LiteLLM discovery: %w", err)
	}

	var out []LiteLLMPodInfo
	for _, pod := range pods.Items {
		if pod.Status.Phase != corev1.PodRunning {
			continue
		}
		if pod.Status.PodIP == "" {
			continue
		}
		port, image := detectLiteLLMPod(&pod)
		if image == "" {
			continue
		}
		out = append(out, LiteLLMPodInfo{
			Namespace: pod.Namespace,
			Name:      pod.Name,
			IP:        pod.Status.PodIP,
			Port:      port,
			Image:     image,
			NodeName:  pod.Spec.NodeName,
			Readiness: readinessOf(&pod, image, time.Now()),
		})
	}
	return out, nil
}

// detectLiteLLMPod returns (port, image) for a pod that looks like a LiteLLM
// proxy, or (0, "") otherwise.
func detectLiteLLMPod(pod *corev1.Pod) (int32, string) {
	var firstPort int32
	for _, container := range pod.Spec.Containers {
		if firstPort == 0 && len(container.Ports) > 0 {
			firstPort = container.Ports[0].ContainerPort
		}
		image := container.Image
		if strings.Contains(strings.ToLower(image), "litellm") {
			return portOrDefaultWith(firstPort, 4000), image
		}
		// Also match command/args (e.g. "litellm --config ...").
		cmd := strings.ToLower(strings.Join(append(container.Command, container.Args...), " "))
		if strings.Contains(cmd, "litellm") {
			return portOrDefaultWith(firstPort, 4000), image
		}
	}
	return 0, ""
}

// NodePlacement summarizes the hardware a workload runs on: node instance
// type and GPU model/count (same label precedence as the node views).
type NodePlacement struct {
	NodeName     string `json:"nodeName"`
	Hostname     string `json:"hostname,omitempty"` // kubernetes.io/hostname label (falls back to node name)
	InstanceType string `json:"instanceType,omitempty"`
	Zone         string `json:"zone,omitempty"` // topology.kubernetes.io/zone
	GPUModel     string `json:"gpuModel,omitempty"`
	GPUCapacity  int    `json:"gpuCapacity,omitempty"`
	// CapacityType is "spot" or "on-demand" (karpenter.sh/capacity-type, else
	// the EKS managed node group label; empty when neither is set).
	CapacityType string `json:"capacityType,omitempty"`
	// GPUMemTotalMiB is the node's total GPU memory (nvidia.com/gpu.memory x
	// count, else the HAMi nvidia.com/gpumem capacity); 0 when unknown.
	GPUMemTotalMiB float64 `json:"gpuMemTotalMiB,omitempty"`
}

// placementCapacityType reads spot vs on-demand from node labels: Karpenter's
// karpenter.sh/capacity-type, else EKS managed node groups'
// eks.amazonaws.com/capacityType (SPOT / ON_DEMAND). Unlike nodeCapacityType
// it returns "" when unknown, so callers can say the price is an assumption.
func placementCapacityType(labels map[string]string) string {
	if v := labels["karpenter.sh/capacity-type"]; v != "" {
		return v
	}
	switch labels["eks.amazonaws.com/capacityType"] {
	case "SPOT":
		return "spot"
	case "ON_DEMAND":
		return "on-demand"
	}
	return ""
}

// nodeGPUMemTotalMiB is the node's total GPU memory: the per-GPU
// nvidia.com/gpu.memory label times the GPU count, else the HAMi
// nvidia.com/gpumem capacity (a node total). 0 when unknown.
func nodeGPUMemTotalMiB(node *corev1.Node, gpuCount int) float64 {
	if v, ok := node.Labels["nvidia.com/gpu.memory"]; ok && gpuCount > 0 {
		if per, err := strconv.ParseFloat(v, 64); err == nil && per > 0 {
			return per * float64(gpuCount)
		}
	}
	if q, ok := node.Status.Capacity[corev1.ResourceName("nvidia.com/gpumem")]; ok && !q.IsZero() {
		return float64(q.Value())
	}
	return 0
}

// GetNodePlacement returns instance type and GPU info for the requested nodes.
// Nodes that no longer exist are simply absent from the result.
func (c *Client) GetNodePlacement(ctx context.Context, nodeNames []string) (map[string]NodePlacement, error) {
	want := make(map[string]bool, len(nodeNames))
	for _, n := range nodeNames {
		if n != "" {
			want[n] = true
		}
	}
	if len(want) == 0 {
		return map[string]NodePlacement{}, nil
	}

	nodes, err := c.clientset.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("failed to list nodes for placement: %w", err)
	}

	out := make(map[string]NodePlacement, len(want))
	for _, node := range nodes.Items {
		if !want[node.Name] {
			continue
		}
		out[node.Name] = nodePlacementOf(&node)
	}
	return out, nil
}

// nodePlacementOf reads a node's hardware from its labels and capacity.
func nodePlacementOf(node *corev1.Node) NodePlacement {
	placement := NodePlacement{
		NodeName:     node.Name,
		InstanceType: node.Labels["node.kubernetes.io/instance-type"],
		Zone:         node.Labels["topology.kubernetes.io/zone"],
		GPUModel:     node.Labels["nvidia.com/gpu.product"],
		Hostname:     node.Labels["kubernetes.io/hostname"],
	}
	// Fall back to the node name when the hostname label is unset (the
	// label is standard on AWS nodes; bare-metal/homelab nodes may lack it).
	if placement.Hostname == "" {
		placement.Hostname = node.Name
	}
	// nvidia.com/gpu.count label wins (MIG/time-slicing inflates Status.Capacity).
	if v, ok := node.Labels["nvidia.com/gpu.count"]; ok {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			placement.GPUCapacity = n
		}
	}
	if placement.GPUCapacity == 0 {
		if gpu, ok := node.Status.Capacity[corev1.ResourceName("nvidia.com/gpu")]; ok {
			placement.GPUCapacity = int(gpu.Value())
		}
	}
	placement.CapacityType = placementCapacityType(node.Labels)
	placement.GPUMemTotalMiB = nodeGPUMemTotalMiB(node, placement.GPUCapacity)
	return placement
}

// ListGPUNodes returns the placement of every node that has GPUs, whether or
// not anything runs on them.
func (c *Client) ListGPUNodes(ctx context.Context) ([]NodePlacement, error) {
	nodes, err := c.clientset.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("failed to list GPU nodes: %w", err)
	}
	var out []NodePlacement
	for i := range nodes.Items {
		if p := nodePlacementOf(&nodes.Items[i]); p.GPUCapacity > 0 {
			out = append(out, p)
		}
	}
	return out, nil
}

// NodeType is a node's instance type and region, from its labels.
type NodeType struct{ InstanceType, Region string }

// NodeTypes returns the type and region of every node, by node name.
func (c *Client) NodeTypes(ctx context.Context) (map[string]NodeType, error) {
	nodes, err := c.clientset.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("failed to list nodes: %w", err)
	}
	out := make(map[string]NodeType, len(nodes.Items))
	for _, n := range nodes.Items {
		out[n.Name] = NodeType{
			InstanceType: n.Labels["node.kubernetes.io/instance-type"],
			Region:       n.Labels["topology.kubernetes.io/region"],
		}
	}
	return out, nil
}

// KarpenterPodInfo represents information about a Karpenter pod
type KarpenterPodInfo struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
	Ready     string `json:"ready"`
	Status    string `json:"status"`
	Age       string `json:"age"`
}

// FindKarpenterPods finds all Karpenter pods in the cluster
func (c *Client) FindKarpenterPods(ctx context.Context) ([]KarpenterPodInfo, error) {
	// Search in all namespaces for pods with label app.kubernetes.io/name=karpenter
	pods, err := c.clientset.CoreV1().Pods("").List(ctx, metav1.ListOptions{
		LabelSelector: "app.kubernetes.io/name=karpenter",
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list Karpenter pods: %w", err)
	}

	var karpenterPods []KarpenterPodInfo
	for _, pod := range pods.Items {
		// Calculate ready status
		ready := "0/0"
		if len(pod.Status.ContainerStatuses) > 0 {
			readyCount := 0
			for _, cs := range pod.Status.ContainerStatuses {
				if cs.Ready {
					readyCount++
				}
			}
			ready = fmt.Sprintf("%d/%d", readyCount, len(pod.Status.ContainerStatuses))
		}

		// Calculate age
		age := time.Since(pod.CreationTimestamp.Time)
		ageStr := ""
		if age.Hours() >= 24 {
			ageStr = fmt.Sprintf("%dd", int(age.Hours()/24))
		} else if age.Hours() >= 1 {
			ageStr = fmt.Sprintf("%dh", int(age.Hours()))
		} else {
			ageStr = fmt.Sprintf("%dm", int(age.Minutes()))
		}

		karpenterPods = append(karpenterPods, KarpenterPodInfo{
			Name:      pod.Name,
			Namespace: pod.Namespace,
			Ready:     ready,
			Status:    string(pod.Status.Phase),
			Age:       ageStr,
		})
	}

	return karpenterPods, nil
}

// karpenterPodLabelKey/Value identify Karpenter controller pods
// (app.kubernetes.io/name=karpenter). It is the same label FindKarpenterPods
// uses to discover them, and is the gate that keeps GetKarpenterLogs from
// becoming a cluster-wide log dumper (the RBAC grants pods/log broadly, so
// the application must enforce the constraint).
const (
	karpenterPodLabelKey   = "app.kubernetes.io/name"
	karpenterPodLabelValue = "karpenter"
)

// ErrNotKarpenterPod is returned by GetKarpenterLogs when the requested pod
// does not carry the Karpenter label. Callers surface it as a 403 rather than
// a 500, since it is a policy decision, not a server fault.
var ErrNotKarpenterPod = errors.New("not a Karpenter pod")

// isKarpenterPod reports whether the pod carries the Karpenter label.
func isKarpenterPod(pod *corev1.Pod) bool {
	return pod != nil && pod.Labels[karpenterPodLabelKey] == karpenterPodLabelValue
}

// GetKarpenterLogs gets logs from a Karpenter pod, optionally filtered for ERROR level.
// It verifies the pod actually carries the Karpenter label before fetching, so a
// caller cannot point it at an arbitrary pod in an arbitrary namespace.
func (c *Client) GetKarpenterLogs(ctx context.Context, namespace, podName string, errorOnly bool, tailLines *int64) ([]string, error) {
	pod, err := c.clientset.CoreV1().Pods(namespace).Get(ctx, podName, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("failed to get pod %s/%s: %w", namespace, podName, err)
	}
	if !isKarpenterPod(pod) {
		return nil, fmt.Errorf("%s/%s: %w", namespace, podName, ErrNotKarpenterPod)
	}

	// Get pod logs
	opts := &corev1.PodLogOptions{
		Container: "", // Use default container
	}
	if tailLines != nil {
		opts.TailLines = tailLines
	}

	req := c.clientset.CoreV1().Pods(namespace).GetLogs(podName, opts)
	stream, err := req.Stream(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get log stream: %w", err)
	}
	defer func() {
		_ = stream.Close() // Ignore close errors
	}()

	var logs []string
	scanner := bufio.NewScanner(stream)
	for scanner.Scan() {
		line := scanner.Text()

		// If errorOnly is true, filter for ERROR level logs
		if errorOnly {
			// Check if line contains ERROR level (JSON format)
			if strings.Contains(line, `"level":"ERROR"`) || strings.Contains(line, `"level":"error"`) {
				logs = append(logs, line)
			}
		} else {
			logs = append(logs, line)
		}
	}

	if err := scanner.Err(); err != nil && err != io.EOF {
		return nil, fmt.Errorf("failed to read log stream: %w", err)
	}

	return logs, nil
}
