package kubernetes

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Volume states.
const (
	VolumeInUse    = "in-use"   // a pod that has not finished mounts it
	VolumeUnused   = "unused"   // claimed, but no pod mounts it now
	VolumeReleased = "released" // its claim is gone and the disk was kept
	VolumePending  = "pending"  // claimed, no disk yet
	VolumeLost     = "lost"     // claimed, but its volume is gone
)

const (
	ebsCSIDriver      = "ebs.csi.aws.com"
	scalewayCSIDriver = "csi.scaleway.com"
	ebsInTreePlugin   = "kubernetes.io/aws-ebs"
	volumeListLimit   = 5000
	maxVolumeListing  = 200
)

// Volume is one disk the cluster keeps: a claim with its volume, or a volume
// whose claim is gone.
type Volume struct {
	Namespace     string  `json:"namespace"`
	Name          string  `json:"name"` // the claim; for a released volume, the claim it had
	PV            string  `json:"pv,omitempty"`
	Class         string  `json:"class,omitempty"`
	Driver        string  `json:"driver,omitempty"`
	EBSType       string  `json:"ebsType,omitempty"` // what it is priced as: gp3, io2... on EBS, sbs-5k or sbs-15k on Scaleway; empty when not known
	SizeGiB       float64 `json:"sizeGiB"`
	State         string  `json:"state"`
	ReclaimPolicy string  `json:"reclaimPolicy,omitempty"`
	// CanGrow is whether its StorageClass lets a claim ask for more; nil when
	// not known.
	CanGrow   *bool     `json:"canGrow,omitempty"`
	Workloads []string  `json:"workloads,omitempty"` // that mount it, by name
	CreatedAt time.Time `json:"createdAt"`
	// ReleasedAt is when the claim went away; nil when Kubernetes did not
	// record it.
	ReleasedAt *time.Time `json:"releasedAt,omitempty"`
}

// VolumeList is every volume, and what could not be read.
type VolumeList struct {
	Volumes []Volume
	// ReleasedHidden is true when the service account may not list
	// PersistentVolumes: volumes without a claim are then missing.
	ReleasedHidden bool
	// TypesHidden is true when StorageClasses may not be listed: volumes then
	// have no EBSType.
	TypesHidden bool
}

// ListVolumes lists the claims and volumes of the cluster with the workloads
// that mount them. Without permission for the cluster-wide kinds
// (PersistentVolumes, StorageClasses) it answers with the claims alone and
// says what is missing. Not knowing the pods is an error: every volume would
// look unused.
func (c *Client) ListVolumes(ctx context.Context) (*VolumeList, error) {
	var claims []corev1.PersistentVolumeClaim
	if err := eachPage(func(o metav1.ListOptions) (string, error) {
		l, err := c.clientset.CoreV1().PersistentVolumeClaims("").List(ctx, o)
		if err != nil {
			return "", err
		}
		claims = append(claims, l.Items...)
		return l.Continue, nil
	}); err != nil {
		return nil, fmt.Errorf("failed to list volume claims: %w", err)
	}

	mounts := map[string]map[string]bool{} // "namespace/claim" -> workloads
	if err := eachPage(func(o metav1.ListOptions) (string, error) {
		l, err := c.clientset.CoreV1().Pods("").List(ctx, o)
		if err != nil {
			return "", err
		}
		for i := range l.Items {
			addMounts(mounts, &l.Items[i])
		}
		return l.Continue, nil
	}); err != nil {
		return nil, fmt.Errorf("failed to list pods: %w", err)
	}

	out := &VolumeList{}
	pvs := map[string]*corev1.PersistentVolume{}
	err := eachPage(func(o metav1.ListOptions) (string, error) {
		l, err := c.clientset.CoreV1().PersistentVolumes().List(ctx, o)
		if err != nil {
			return "", err
		}
		for i := range l.Items {
			pvs[l.Items[i].Name] = &l.Items[i]
		}
		return l.Continue, nil
	})
	if out.ReleasedHidden = IsForbidden(err); err != nil && !out.ReleasedHidden {
		return nil, fmt.Errorf("failed to list persistent volumes: %w", err)
	}

	classes := map[string]*storagev1.StorageClass{}
	classList, err := c.clientset.StorageV1().StorageClasses().List(ctx, metav1.ListOptions{})
	if out.TypesHidden = IsForbidden(err); err != nil && !out.TypesHidden {
		return nil, fmt.Errorf("failed to list storage classes: %w", err)
	}
	if err == nil {
		for i := range classList.Items {
			classes[classList.Items[i].Name] = &classList.Items[i]
		}
	}

	claimed := map[string]bool{}
	for i := range claims {
		pvc := &claims[i]
		pv := pvs[pvc.Spec.VolumeName]
		if pv != nil {
			claimed[pv.Name] = true
		}
		out.Volumes = append(out.Volumes, claimVolume(pvc, pv, classes, mounts[pvc.Namespace+"/"+pvc.Name]))
	}
	for name, pv := range pvs {
		if !claimed[name] {
			out.Volumes = append(out.Volumes, releasedVolume(pv, classes))
		}
	}
	sort.Slice(out.Volumes, func(i, j int) bool {
		a, b := out.Volumes[i], out.Volumes[j]
		if a.Namespace != b.Namespace {
			return a.Namespace < b.Namespace
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.PV < b.PV
	})
	return out, nil
}

func eachPage(list func(metav1.ListOptions) (next string, err error)) error {
	opts := metav1.ListOptions{Limit: volumeListLimit}
	for page := 0; page < maxVolumeListing; page++ {
		next, err := list(opts)
		if err != nil || next == "" {
			return err
		}
		opts.Continue = next
	}
	return fmt.Errorf("the list did not end after %d pages", maxVolumeListing)
}

// addMounts records the claims a pod mounts. A pod that has finished holds
// nothing.
func addMounts(mounts map[string]map[string]bool, pod *corev1.Pod) {
	if pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed {
		return
	}
	for _, v := range pod.Spec.Volumes {
		claim := ""
		switch {
		case v.PersistentVolumeClaim != nil:
			claim = v.PersistentVolumeClaim.ClaimName
		case v.Ephemeral != nil: // Kubernetes names the claim after the pod
			claim = pod.Name + "-" + v.Name
		default:
			continue
		}
		workload := pod.Name
		if info, _ := buildPodInfoFromObject(pod); info != nil {
			workload = info.WorkloadName
		}
		key := pod.Namespace + "/" + claim
		if mounts[key] == nil {
			mounts[key] = map[string]bool{}
		}
		mounts[key][workload] = true
	}
}

func claimVolume(pvc *corev1.PersistentVolumeClaim, pv *corev1.PersistentVolume, classes map[string]*storagev1.StorageClass, workloads map[string]bool) Volume {
	v := Volume{Namespace: pvc.Namespace, Name: pvc.Name, PV: pvc.Spec.VolumeName, CreatedAt: pvc.CreationTimestamp.Time, State: VolumeUnused}
	if pvc.Spec.StorageClassName != nil {
		v.Class = *pvc.Spec.StorageClassName
	}
	for w := range workloads {
		v.Workloads = append(v.Workloads, w)
	}
	sort.Strings(v.Workloads)
	switch {
	case pvc.Status.Phase == corev1.ClaimPending:
		v.State = VolumePending
	case pvc.Status.Phase == corev1.ClaimLost:
		v.State = VolumeLost
	case len(v.Workloads) > 0:
		v.State = VolumeInUse
	}
	v.SizeGiB = gib(pvc.Spec.Resources.Requests[corev1.ResourceStorage])
	if q, ok := pvc.Status.Capacity[corev1.ResourceStorage]; ok {
		v.SizeGiB = gib(q)
	}
	fromPV(&v, pv)
	setEBSType(&v, classes)
	// An attributes class can change the type of a disk after it was made.
	if pvc.Status.CurrentVolumeAttributesClassName != nil && *pvc.Status.CurrentVolumeAttributesClassName != "" {
		v.EBSType = ""
	}
	return v
}

func releasedVolume(pv *corev1.PersistentVolume, classes map[string]*storagev1.StorageClass) Volume {
	v := Volume{Name: pv.Name, PV: pv.Name, CreatedAt: pv.CreationTimestamp.Time, State: VolumeReleased}
	if ref := pv.Spec.ClaimRef; ref != nil {
		v.Namespace, v.Name = ref.Namespace, ref.Name
	}
	if t := pv.Status.LastPhaseTransitionTime; t != nil && pv.Status.Phase == corev1.VolumeReleased {
		v.ReleasedAt = &t.Time
	}
	fromPV(&v, pv)
	setEBSType(&v, classes)
	return v
}

func fromPV(v *Volume, pv *corev1.PersistentVolume) {
	if pv == nil {
		return
	}
	v.Class = pv.Spec.StorageClassName
	v.ReclaimPolicy = string(pv.Spec.PersistentVolumeReclaimPolicy)
	if q, ok := pv.Spec.Capacity[corev1.ResourceStorage]; ok {
		v.SizeGiB = gib(q)
	}
	switch {
	case pv.Spec.CSI != nil:
		v.Driver = pv.Spec.CSI.Driver
	case pv.Spec.AWSElasticBlockStore != nil:
		v.Driver = ebsInTreePlugin
	}
}

// setEBSType reads the type of a volume, and whether it can grow, from its
// StorageClass, whose
// parameters cannot be changed. Kubernetes does not keep it anywhere else.
func setEBSType(v *Volume, classes map[string]*storagev1.StorageClass) {
	class := classes[v.Class]
	if class == nil {
		return
	}
	if v.PV != "" {
		grows := class.AllowVolumeExpansion != nil && *class.AllowVolumeExpansion
		v.CanGrow = &grows
	}
	if v.Driver == "" && v.PV != "" {
		v.Driver = class.Provisioner
	}
	if class.Provisioner == scalewayCSIDriver {
		if v.Driver == scalewayCSIDriver {
			v.EBSType = scalewayVolumeType(class.Parameters)
		}
		return
	}
	fallback := ""
	switch class.Provisioner {
	case ebsCSIDriver:
		fallback = "gp3"
	case ebsInTreePlugin:
		fallback = "gp2"
	default:
		return
	}
	if v.Driver != ebsCSIDriver && v.Driver != ebsInTreePlugin {
		return // the class was made again for another driver
	}
	v.EBSType = fallback
	for key, value := range class.Parameters {
		if strings.EqualFold(key, "type") && value != "" {
			v.EBSType = strings.ToLower(value)
		}
	}
}

// scalewayVolumeType is 5,000 IOPS unless the class asks for more.
func scalewayVolumeType(parameters map[string]string) string {
	iops := "5000"
	for key, value := range parameters {
		if strings.EqualFold(key, "iops") && value != "" {
			iops = value
		}
	}
	return map[string]string{"5000": "sbs-5k", "15000": "sbs-15k"}[iops]
}

func gib(q resource.Quantity) float64 {
	return float64(q.Value()) / (1 << 30)
}
