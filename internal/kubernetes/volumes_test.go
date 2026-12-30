package kubernetes

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

func size(s string) corev1.ResourceList {
	return corev1.ResourceList{corev1.ResourceStorage: resource.MustParse(s)}
}

func claim(name, class, pv, requested string, phase corev1.PersistentVolumeClaimPhase) *corev1.PersistentVolumeClaim {
	return &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: name},
		Spec:       corev1.PersistentVolumeClaimSpec{StorageClassName: &class, VolumeName: pv, Resources: corev1.VolumeResourceRequirements{Requests: size(requested)}},
		Status:     corev1.PersistentVolumeClaimStatus{Phase: phase},
	}
}

func ebsVolume(name, class, capacity string, phase corev1.PersistentVolumePhase) *corev1.PersistentVolume {
	return &corev1.PersistentVolume{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec: corev1.PersistentVolumeSpec{
			StorageClassName: class, Capacity: size(capacity), PersistentVolumeReclaimPolicy: corev1.PersistentVolumeReclaimRetain,
			PersistentVolumeSource: corev1.PersistentVolumeSource{CSI: &corev1.CSIPersistentVolumeSource{Driver: ebsCSIDriver}},
		},
		Status: corev1.PersistentVolumeStatus{Phase: phase},
	}
}

func podWith(name string, phase corev1.PodPhase, volumes ...corev1.Volume) *corev1.Pod {
	return &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: name}, Spec: corev1.PodSpec{Volumes: volumes}, Status: corev1.PodStatus{Phase: phase}}
}

func mount(claim string) corev1.Volume {
	return corev1.Volume{Name: "v", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claim}}}
}

func volumeFixtures() []runtime.Object {
	db := podWith("db-0", corev1.PodRunning, mount("data-db-0"))
	db.OwnerReferences = []metav1.OwnerReference{{Kind: "StatefulSet", Name: "db"}}
	released := ebsVolume("pv-old", "slow", "50Gi", corev1.VolumeReleased)
	released.Spec.ClaimRef = &corev1.ObjectReference{Namespace: "shop", Name: "old"}
	at := metav1.NewTime(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	released.Status.LastPhaseTransitionTime = &at
	changed := claim("changed", "fast", "", "1Gi", corev1.ClaimBound)
	attributes := "gold"
	changed.Status.CurrentVolumeAttributesClassName = &attributes
	return []runtime.Object{
		&storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "fast"}, Provisioner: ebsCSIDriver, AllowVolumeExpansion: new(true)},
		&storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "slow"}, Provisioner: ebsCSIDriver, Parameters: map[string]string{"Type": "SC1"}},
		&storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "shared"}, Provisioner: "efs.csi.aws.com"},
		// The volume was grown: what counts is its capacity, not the request.
		claim("data-db-0", "fast", "pv-db", "10Gi", corev1.ClaimBound), ebsVolume("pv-db", "fast", "20Gi", corev1.VolumeBound),
		claim("done", "fast", "pv-done", "5Gi", corev1.ClaimBound), ebsVolume("pv-done", "fast", "5Gi", corev1.VolumeBound),
		claim("web-cache", "shared", "", "1Gi", corev1.ClaimBound),
		claim("waiting", "fast", "", "3Gi", corev1.ClaimPending),
		changed, released, db,
		podWith("import-1", corev1.PodSucceeded, mount("done")),
		podWith("web", corev1.PodRunning, corev1.Volume{Name: "cache", VolumeSource: corev1.VolumeSource{Ephemeral: &corev1.EphemeralVolumeSource{}}}),
	}
}

func TestListVolumes(t *testing.T) {
	c := NewClientWithClientset(fake.NewClientset(volumeFixtures()...))
	list, err := c.ListVolumes(context.Background())
	if err != nil || list.ReleasedHidden || list.TypesHidden {
		t.Fatalf("ListVolumes = %+v, %v", list, err)
	}
	got := map[string]Volume{}
	for _, v := range list.Volumes {
		got[v.Name] = v
	}
	if len(got) != 6 {
		t.Fatalf("%d volumes, want 6: %+v", len(got), list.Volumes)
	}
	for name, want := range map[string]struct {
		state, ebs string
		size       float64
		workloads  []string
	}{
		"data-db-0": {VolumeInUse, "gp3", 20, []string{"db"}},
		"done":      {VolumeUnused, "gp3", 5, nil},         // its only pod has finished
		"web-cache": {VolumeInUse, "", 1, []string{"web"}}, // ephemeral claim; not EBS
		"waiting":   {VolumePending, "", 3, nil},           // no disk yet
		"changed":   {VolumeUnused, "", 1, nil},            // its type may not be the class's
		"old":       {VolumeReleased, "sc1", 50, nil},      // only the volume is left
	} {
		v := got[name]
		if v.State != want.state || v.EBSType != want.ebs || v.SizeGiB != want.size || !reflect.DeepEqual(v.Workloads, want.workloads) {
			t.Errorf("%s = %+v, want %+v", name, v, want)
		}
	}
	if db, old, waiting := got["data-db-0"].CanGrow, got["old"].CanGrow, got["waiting"].CanGrow; db == nil || !*db || old == nil || *old || waiting != nil {
		t.Errorf("can grow: %v, %v, %v", db, old, waiting)
	}
	if at := got["old"].ReleasedAt; at == nil || at.Day() != 2 {
		t.Errorf("releasedAt = %v", at)
	}
}

func refuse(cs *fake.Clientset, kind string, err error) {
	cs.PrependReactor("list", kind, func(k8stesting.Action) (bool, runtime.Object, error) { return true, nil, err })
}

func TestListVolumesWithoutClusterWidePermissions(t *testing.T) {
	cs := fake.NewClientset(volumeFixtures()...)
	refuse(cs, "persistentvolumes", k8serrors.NewForbidden(schema.GroupResource{Resource: "persistentvolumes"}, "", nil))
	refuse(cs, "storageclasses", k8serrors.NewForbidden(schema.GroupResource{Resource: "storageclasses"}, "", nil))
	list, err := NewClientWithClientset(cs).ListVolumes(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !list.ReleasedHidden || !list.TypesHidden || len(list.Volumes) != 5 {
		t.Errorf("hidden %v %v, %d volumes", list.ReleasedHidden, list.TypesHidden, len(list.Volumes))
	}
}

// Without the pods, or after a failed list, volumes in use would look unused
// or missing.
func TestListVolumesFailsRatherThanGuess(t *testing.T) {
	for _, kind := range []string{"pods", "persistentvolumeclaims", "persistentvolumes", "storageclasses"} {
		cs := fake.NewClientset(volumeFixtures()...)
		refuse(cs, kind, errors.New("boom"))
		if _, err := NewClientWithClientset(cs).ListVolumes(context.Background()); err == nil {
			t.Errorf("%s: no error", kind)
		}
	}
}

func TestScalewayVolumeType(t *testing.T) {
	classes := map[string]*storagev1.StorageClass{
		"plain": {Provisioner: scalewayCSIDriver},
		"fast":  {Provisioner: scalewayCSIDriver, Parameters: map[string]string{"iops": "15000"}},
		"odd":   {Provisioner: scalewayCSIDriver, Parameters: map[string]string{"iops": "7000"}},
	}
	for class, want := range map[string]string{"plain": "sbs-5k", "fast": "sbs-15k", "odd": "", "gone": ""} {
		v := Volume{Class: class, Driver: scalewayCSIDriver}
		if setEBSType(&v, classes); v.EBSType != want {
			t.Errorf("%s = %q, want %q", class, v.EBSType, want)
		}
	}
	v := Volume{Class: "plain", Driver: "nfs.csi.k8s.io"}
	if setEBSType(&v, classes); v.EBSType != "" {
		t.Errorf("a volume of another driver is %q", v.EBSType)
	}
}
