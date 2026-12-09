package core

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

func pvc(ns, name, class, req string, phase corev1.PersistentVolumeClaimPhase, volume string) *corev1.PersistentVolumeClaim {
	c := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name},
		Spec: corev1.PersistentVolumeClaimSpec{
			VolumeName: volume,
			Resources:  corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse(req)}},
		},
		Status: corev1.PersistentVolumeClaimStatus{Phase: phase},
	}
	if class != "-" {
		c.Spec.StorageClassName = &class
	}
	return c
}

func TestStorageSummaryTotalsByClass(t *testing.T) {
	f := newFixture(t)
	kube := f.clusters["dev"].kube
	ctx := context.Background()
	yes, del := true, corev1.PersistentVolumeReclaimDelete
	_, err := kube.StorageV1().StorageClasses().Create(ctx, &storagev1.StorageClass{
		ObjectMeta:           metav1.ObjectMeta{Name: "gp3", Annotations: map[string]string{"storageclass.kubernetes.io/is-default-class": "true"}},
		Provisioner:          "ebs.csi.aws.com",
		ReclaimPolicy:        &del,
		AllowVolumeExpansion: &yes,
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	_, err = kube.StorageV1().StorageClasses().Create(ctx, &storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "lvm"}, Provisioner: "topolvm.io"}, metav1.CreateOptions{})
	require.NoError(t, err)
	_, err = kube.CoreV1().PersistentVolumes().Create(ctx, &corev1.PersistentVolume{
		ObjectMeta: metav1.ObjectMeta{Name: "pv-a"},
		Spec:       corev1.PersistentVolumeSpec{Capacity: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("25Gi")}},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	for _, c := range []*corev1.PersistentVolumeClaim{
		pvc("ml", "a", "gp3", "20Gi", corev1.ClaimBound, "pv-a"),
		pvc("ml", "b", "gp3", "5Gi", corev1.ClaimPending, ""),
		pvc("ml", "c", "lvm", "1Gi", corev1.ClaimLost, ""),
		pvc("ml", "d", "-", "1Gi", corev1.ClaimPending, ""),
	} {
		_, err := kube.CoreV1().PersistentVolumeClaims(c.Namespace).Create(ctx, c, metav1.CreateOptions{})
		require.NoError(t, err)
	}
	q := resource.MustParse("100Gi")
	_, err = kube.StorageV1().CSIStorageCapacities("kube-system").Create(ctx, &storagev1.CSIStorageCapacity{
		ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: "cap"}, StorageClassName: "lvm", Capacity: &q,
	}, metav1.CreateOptions{})
	require.NoError(t, err)

	s, err := f.core.StorageSummary(ctx, "dev")
	require.NoError(t, err)
	require.Len(t, s.Classes, 3)
	assert.Equal(t, "(none)", s.Classes[0].Provisioner, "sorted by provisioner")
	gp3 := s.Classes[1]
	assert.Equal(t, "gp3", gp3.Name)
	assert.True(t, gp3.Default)
	assert.True(t, gp3.AllowExpansion)
	assert.Equal(t, "Delete", gp3.ReclaimPolicy)
	assert.Equal(t, 2, gp3.Claims)
	assert.Equal(t, 1, gp3.Bound)
	assert.Equal(t, 1, gp3.Pending)
	assert.Equal(t, int64(25<<30), gp3.RequestedBytes)
	assert.Equal(t, int64(25<<30), gp3.CapacityBytes, "bound volume size")
	assert.False(t, gp3.PoolReported)
	lvm := s.Classes[2]
	assert.Equal(t, 1, lvm.Lost)
	assert.True(t, lvm.PoolReported)
	assert.Equal(t, int64(100<<30), lvm.PoolBytes)
	assert.Empty(t, s.UsageError, "no mounted claims: nothing to ask the kubelets")
}

func TestVolumeStatsReadsPVCsAndReportsRefusal(t *testing.T) {
	summary := []byte(`{"pods":[{"volume":[
	  {"name":"tmp","usedBytes":1},
	  {"pvcRef":{"name":"data","namespace":"ml"},"usedBytes":5,"capacityBytes":20,"availableBytes":15,"inodesUsed":3,"inodes":100}
	]}]}`)
	got, msg := volumeStatsWith(context.Background(), func(_ context.Context, node string) ([]byte, error) {
		if node == "bad" {
			return nil, errors.New("timeout")
		}
		return summary, nil
	}, []string{"n1", "bad"})
	assert.Equal(t, map[string]VolumeUsage{"ml/data": {UsedBytes: 5, CapacityBytes: 20, AvailableBytes: 15, InodesUsed: 3, Inodes: 100}}, got)
	assert.Equal(t, "Some nodes did not report volume usage", msg)

	_, msg = volumeStatsWith(context.Background(), func(context.Context, string) ([]byte, error) {
		return nil, k8serrors.NewForbidden(schema.GroupResource{Resource: "nodes/proxy"}, "n1", errors.New("rbac"))
	}, []string{"n1"})
	assert.Contains(t, msg, "nodes/proxy")
}
