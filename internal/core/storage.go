package core

import (
	"context"
	"encoding/json"
	"sort"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/pager"

	"github.com/SeptBlast/spar/internal/apierr"
)

// VolumeUsage is one mounted PVC's filesystem usage, from the kubelet
// stats of the node it is mounted on. Bytes; inodes are counts.
type VolumeUsage struct {
	UsedBytes      int64 `json:"usedBytes"`
	CapacityBytes  int64 `json:"capacityBytes"`
	AvailableBytes int64 `json:"availableBytes"`
	InodesUsed     int64 `json:"inodesUsed,omitempty"`
	Inodes         int64 `json:"inodes,omitempty"`
}

// StorageClassUsage totals one StorageClass. Requested sums the claims'
// requests, Capacity the bound volumes' sizes, Used the mounted claims'
// usage (UsedClaims of them reported it). PoolBytes is the free capacity
// the CSI driver publishes (CSIStorageCapacity), when PoolReported.
type StorageClassUsage struct {
	Name           string `json:"name"`
	Provisioner    string `json:"provisioner"`
	Default        bool   `json:"default,omitempty"`
	ReclaimPolicy  string `json:"reclaimPolicy,omitempty"`
	AllowExpansion bool   `json:"allowExpansion,omitempty"`
	Claims         int    `json:"claims"`
	Bound          int    `json:"bound"`
	Pending        int    `json:"pending"`
	Lost           int    `json:"lost"`
	RequestedBytes int64  `json:"requestedBytes"`
	CapacityBytes  int64  `json:"capacityBytes"`
	UsedBytes      int64  `json:"usedBytes"`
	UsedClaims     int    `json:"usedClaims"`
	PoolBytes      int64  `json:"poolBytes,omitempty"`
	PoolReported   bool   `json:"poolReported,omitempty"`
	MaxVolumeBytes int64  `json:"maxVolumeBytes,omitempty"`
}

// StorageSummary is a cluster's storage by class (sorted by provisioner,
// then name) and the usage of every mounted claim, keyed "ns/name".
// UsageError says why usage is missing (e.g. no nodes/proxy permission);
// the allocated numbers are complete either way.
type StorageSummary struct {
	Classes    []StorageClassUsage    `json:"classes"`
	Volumes    map[string]VolumeUsage `json:"volumes"`
	UsageError string                 `json:"usageError,omitempty"`
}

const (
	// statsConcurrency bounds parallel kubelet stats calls.
	statsConcurrency = 8
	statsTimeout     = 10 * time.Second
)

// StorageSummary totals PVCs per StorageClass and adds live usage from the
// kubelet stats of nodes that run pods mounting a claim.
func (c *Core) StorageSummary(ctx context.Context, clusterID string) (StorageSummary, error) {
	conn, err := c.conn(ctx, clusterID)
	if err != nil {
		return StorageSummary{}, err
	}
	kube := conn.Kube
	scs, err := kube.StorageV1().StorageClasses().List(ctx, metav1.ListOptions{})
	if err != nil {
		return StorageSummary{}, apierr.FromK8s(err)
	}
	pvcs, err := kube.CoreV1().PersistentVolumeClaims("").List(ctx, metav1.ListOptions{})
	if err != nil {
		return StorageSummary{}, apierr.FromK8s(err)
	}
	pvs, err := kube.CoreV1().PersistentVolumes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return StorageSummary{}, apierr.FromK8s(err)
	}

	byClass := map[string]*StorageClassUsage{}
	for i := range scs.Items {
		sc := &scs.Items[i]
		u := &StorageClassUsage{
			Name:           sc.Name,
			Provisioner:    sc.Provisioner,
			Default:        sc.Annotations["storageclass.kubernetes.io/is-default-class"] == "true",
			AllowExpansion: sc.AllowVolumeExpansion != nil && *sc.AllowVolumeExpansion,
		}
		if sc.ReclaimPolicy != nil {
			u.ReclaimPolicy = string(*sc.ReclaimPolicy)
		}
		byClass[sc.Name] = u
	}
	class := func(name string) *StorageClassUsage {
		u := byClass[name]
		if u == nil {
			// No class, or a class that no longer exists.
			u = &StorageClassUsage{Name: name, Provisioner: "(none)"}
			byClass[name] = u
		}
		return u
	}
	pvSize := map[string]int64{}
	for i := range pvs.Items {
		pv := &pvs.Items[i]
		if q, ok := pv.Spec.Capacity[corev1.ResourceStorage]; ok {
			pvSize[pv.Name] = q.Value()
		}
	}
	claimClass := map[string]*StorageClassUsage{}
	for i := range pvcs.Items {
		pvc := &pvcs.Items[i]
		name := ""
		if pvc.Spec.StorageClassName != nil {
			name = *pvc.Spec.StorageClassName
		}
		u := class(name)
		claimClass[pvc.Namespace+"/"+pvc.Name] = u
		u.Claims++
		switch pvc.Status.Phase {
		case corev1.ClaimBound:
			u.Bound++
		case corev1.ClaimLost:
			u.Lost++
		default:
			u.Pending++
		}
		if q, ok := pvc.Spec.Resources.Requests[corev1.ResourceStorage]; ok {
			u.RequestedBytes += q.Value()
		}
		if size, ok := pvSize[pvc.Spec.VolumeName]; ok {
			u.CapacityBytes += size
		} else if q, ok := pvc.Status.Capacity[corev1.ResourceStorage]; ok {
			u.CapacityBytes += q.Value()
		}
	}

	// Pool capacity, when the CSI driver publishes it. Not every cluster
	// serves or permits the API; absent means "not reported".
	if caps, err := kube.StorageV1().CSIStorageCapacities("").List(ctx, metav1.ListOptions{}); err == nil {
		for i := range caps.Items {
			cs := &caps.Items[i]
			u := byClass[cs.StorageClassName]
			if u == nil {
				continue
			}
			u.PoolReported = true
			if cs.Capacity != nil {
				u.PoolBytes += cs.Capacity.Value()
			}
			if cs.MaximumVolumeSize != nil && cs.MaximumVolumeSize.Value() > u.MaxVolumeBytes {
				u.MaxVolumeBytes = cs.MaximumVolumeSize.Value()
			}
		}
	}

	out := StorageSummary{Volumes: map[string]VolumeUsage{}}
	nodes, err := nodesMountingClaims(ctx, kube.CoreV1().Pods(""))
	if err != nil {
		out.UsageError = apierr.As(err).Message
	} else {
		out.Volumes, out.UsageError = volumeStats(ctx, kube.CoreV1().RESTClient(), nodes)
	}
	for key, v := range out.Volumes {
		if u := claimClass[key]; u != nil {
			u.UsedBytes += v.UsedBytes
			u.UsedClaims++
		}
	}

	for _, u := range byClass {
		out.Classes = append(out.Classes, *u)
	}
	sort.Slice(out.Classes, func(i, j int) bool {
		a, b := out.Classes[i], out.Classes[j]
		if a.Provisioner != b.Provisioner {
			return a.Provisioner < b.Provisioner
		}
		return a.Name < b.Name
	})
	return out, nil
}

type podLister interface {
	List(ctx context.Context, opts metav1.ListOptions) (*corev1.PodList, error)
}

// nodesMountingClaims lists the nodes running a non-terminal pod that
// mounts a PVC: only their kubelets can report claim usage.
func nodesMountingClaims(ctx context.Context, pods podLister) ([]string, error) {
	seen := map[string]bool{}
	pg := pager.New(func(ctx context.Context, opts metav1.ListOptions) (runtime.Object, error) {
		return pods.List(ctx, opts)
	})
	pg.PageSize = podPageSize
	err := pg.EachListItem(ctx, metav1.ListOptions{}, func(o runtime.Object) error {
		p, ok := o.(*corev1.Pod)
		if !ok || p.Spec.NodeName == "" || terminal(p) {
			return nil
		}
		for _, v := range p.Spec.Volumes {
			if v.PersistentVolumeClaim != nil {
				seen[p.Spec.NodeName] = true
				break
			}
		}
		return nil
	})
	if err != nil {
		return nil, apierr.FromK8s(err)
	}
	out := make([]string, 0, len(seen))
	for n := range seen {
		out = append(out, n)
	}
	sort.Strings(out)
	return out, nil
}

// kubeletSummary is the part of the kubelet /stats/summary we read.
type kubeletSummary struct {
	Pods []struct {
		Volume []struct {
			PVCRef *struct {
				Name      string `json:"name"`
				Namespace string `json:"namespace"`
			} `json:"pvcRef"`
			UsedBytes      *int64 `json:"usedBytes"`
			CapacityBytes  *int64 `json:"capacityBytes"`
			AvailableBytes *int64 `json:"availableBytes"`
			InodesUsed     *int64 `json:"inodesUsed"`
			Inodes         *int64 `json:"inodes"`
		} `json:"volume"`
	} `json:"pods"`
}

func val(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

// statsGetter fetches one node's kubelet stats summary.
type statsGetter func(ctx context.Context, node string) ([]byte, error)

// volumeStats reads each node's kubelet stats through the API server proxy
// (needs get on nodes/proxy). A refusal stops with a reason; other per-node
// failures only leave that node's claims out.
func volumeStats(ctx context.Context, rc rest.Interface, nodes []string) (map[string]VolumeUsage, string) {
	return volumeStatsWith(ctx, func(ctx context.Context, node string) ([]byte, error) {
		return rc.Get().Resource("nodes").Name(node).SubResource("proxy").Suffix("stats/summary").DoRaw(ctx)
	}, nodes)
}

func volumeStatsWith(ctx context.Context, get statsGetter, nodes []string) (map[string]VolumeUsage, string) {
	out := map[string]VolumeUsage{}
	var (
		mu       sync.Mutex
		denied   bool
		failures int
		wg       sync.WaitGroup
		sem      = make(chan struct{}, statsConcurrency)
	)
	for _, node := range nodes {
		mu.Lock()
		stop := denied
		mu.Unlock()
		if stop {
			break
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(node string) {
			defer wg.Done()
			defer func() { <-sem }()
			nctx, cancel := context.WithTimeout(ctx, statsTimeout)
			defer cancel()
			raw, err := get(nctx, node)
			var s kubeletSummary
			if err == nil {
				err = json.Unmarshal(raw, &s)
			}
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				if k8serrors.IsForbidden(err) {
					denied = true
				} else {
					failures++
				}
				return
			}
			for _, p := range s.Pods {
				for _, v := range p.Volume {
					if v.PVCRef == nil {
						continue
					}
					out[v.PVCRef.Namespace+"/"+v.PVCRef.Name] = VolumeUsage{
						UsedBytes: val(v.UsedBytes), CapacityBytes: val(v.CapacityBytes), AvailableBytes: val(v.AvailableBytes),
						InodesUsed: val(v.InodesUsed), Inodes: val(v.Inodes),
					}
				}
			}
		}(node)
	}
	wg.Wait()
	switch {
	case denied:
		return out, "Volume usage needs permission to get nodes/proxy"
	case failures > 0:
		return out, "Some nodes did not report volume usage"
	}
	return out, ""
}
