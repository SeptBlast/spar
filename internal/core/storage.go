package core

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/cache"
	"github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/resources"
)

var (
	pvcGVR          = resources.GVR{Version: "v1", Resource: "persistentvolumeclaims"}
	storageClassGVR = resources.GVR{Group: "storage.k8s.io", Version: "v1", Resource: "storageclasses"}
	nodesGVR        = resources.GVR{Version: "v1", Resource: "nodes"}
)

const (
	// statsConcurrency bounds the parallel kubelet stats calls, statsTimeout
	// each of them (so hung nodes do not use up the caller's deadline) and
	// maxStatsBytes each reply.
	statsConcurrency = 8
	statsTimeout     = 5 * time.Second
	maxStatsBytes    = 16 << 20
	// maxNamedNodes is how many failing nodes a notice names.
	maxNamedNodes = 3

	defaultClassAnnotation = "storageclass.kubernetes.io/is-default-class"
	noProvisioner          = "(none)"
	unknownProvisioner     = "(unknown)"
	usageNeedsProxy        = "Volume usage needs permission to get nodes/proxy"
	usageNeedsPods         = "Volume usage needs permission to list pods"
	usageRejected          = "A kubelet stats read was rejected as unauthorized: volume usage is off until you reconnect"
)

// VolumeUsage is one mounted claim's filesystem as the kubelet of its node
// sees it: bytes, and inode counts.
type VolumeUsage struct {
	UsedBytes      int64 `json:"usedBytes"`
	CapacityBytes  int64 `json:"capacityBytes"`
	AvailableBytes int64 `json:"availableBytes"`
	InodesUsed     int64 `json:"inodesUsed,omitempty"`
	Inodes         int64 `json:"inodes,omitempty"`
}

// StorageClassUsage totals the claims of one StorageClass. RequestedBytes
// sums the claims' requests and CapacityBytes the capacity of the bound ones.
// UsedBytes and UsedCapacityBytes sum the usage and filesystem size of the
// UsedClaims mounted claims that reported them. PoolBytes is the free capacity
// the CSI driver publishes (CSIStorageCapacity), when PoolReported.
type StorageClassUsage struct {
	Name              string `json:"name"`
	Provisioner       string `json:"provisioner"`
	Default           bool   `json:"default,omitempty"`
	ReclaimPolicy     string `json:"reclaimPolicy,omitempty"`
	AllowExpansion    bool   `json:"allowExpansion,omitempty"`
	Claims            int    `json:"claims"`
	Bound             int    `json:"bound"`
	Pending           int    `json:"pending"`
	Lost              int    `json:"lost"`
	RequestedBytes    int64  `json:"requestedBytes"`
	CapacityBytes     int64  `json:"capacityBytes"`
	UsedBytes         int64  `json:"usedBytes"`
	UsedCapacityBytes int64  `json:"usedCapacityBytes"`
	UsedClaims        int    `json:"usedClaims"`
	PoolBytes         int64  `json:"poolBytes,omitempty"`
	PoolReported      bool   `json:"poolReported,omitempty"`
}

// StorageSummary is the claims of a cluster by StorageClass (sorted by
// provisioner, then name) and the usage of every mounted claim, keyed
// "namespace/name". UsageError says why usage is missing or partial; Notices
// say what else could not be read. The claim numbers are complete either way.
type StorageSummary struct {
	Classes    []StorageClassUsage    `json:"classes"`
	Volumes    map[string]VolumeUsage `json:"volumes"`
	UsageError string                 `json:"usageError,omitempty"`
	Notices    []string               `json:"notices,omitempty"`
}

// StorageSummary totals the claims of the given namespaces (empty: all) per
// StorageClass and adds live usage from the kubelet stats of the nodes that
// run pods mounting them. It reads running informers where there are any and
// lists otherwise; it never starts one and never dials. A node that does not
// answer is reported in UsageError, and an optional read that is refused or
// fails in UsageError or Notices; only a rejected credential, or no claims to
// total, is an error.
func (c *Core) StorageSummary(ctx context.Context, clusterID string, namespaces []string) (StorageSummary, error) {
	conn, err := c.conn(ctx, clusterID)
	if err != nil {
		return StorageSummary{}, err
	}
	scopes, err := cache.Scopes(ctx, conn.Kube, pvcGVR, true, namespaces)
	if err != nil {
		return StorageSummary{}, c.apiError(clusterID, conn, err)
	}
	out := StorageSummary{Classes: []StorageClassUsage{}, Volumes: map[string]VolumeUsage{}}
	if len(namespaces) > 0 {
		wanted := slices.Clone(namespaces)
		slices.Sort(wanted)
		wanted = slices.Compact(wanted)
		if scopes[0] == "" {
			// With cluster-wide access only the wanted namespaces are read.
			scopes = wanted
		} else if refused := slices.DeleteFunc(wanted, func(ns string) bool { return slices.Contains(scopes, ns) }); len(refused) > 0 {
			out.Notices = append(out.Notices, "No permission to list claims in "+strings.Join(refused, ", ")+": they are left out")
		}
	}
	byClass := map[string]*StorageClassUsage{}
	unlisted := noProvisioner
	err = eachListed(ctx, c, clusterID, storageClassGVR, "",
		func(ctx context.Context, opts metav1.ListOptions) (runtime.Object, error) {
			return conn.Kube.StorageV1().StorageClasses().List(ctx, opts)
		},
		func(sc *storagev1.StorageClass) {
			u := &StorageClassUsage{
				Name:           sc.Name,
				Provisioner:    sc.Provisioner,
				Default:        sc.Annotations[defaultClassAnnotation] == "true",
				AllowExpansion: sc.AllowVolumeExpansion != nil && *sc.AllowVolumeExpansion,
			}
			if sc.ReclaimPolicy != nil {
				u.ReclaimPolicy = string(*sc.ReclaimPolicy)
			}
			byClass[sc.Name] = u
		})
	if err != nil {
		unlisted = unknownProvisioner
		if apierrors.IsForbidden(err) {
			out.Notices = append(out.Notices, "No permission to list StorageClasses: providers are unknown")
		} else {
			ae := c.apiError(clusterID, conn, err)
			if ae.Code == apierr.AuthExpired {
				return StorageSummary{}, ae
			}
			out.Notices = append(out.Notices, "StorageClasses could not be read: "+ae.Message)
		}
	}

	claimClass := map[string]*StorageClassUsage{}
	for _, scope := range scopes {
		err := eachListed(ctx, c, clusterID, pvcGVR, scope,
			func(ctx context.Context, opts metav1.ListOptions) (runtime.Object, error) {
				return conn.Kube.CoreV1().PersistentVolumeClaims(scope).List(ctx, opts)
			},
			func(pvc *corev1.PersistentVolumeClaim) {
				name := ""
				if pvc.Spec.StorageClassName != nil {
					name = *pvc.Spec.StorageClassName
				}
				u := byClass[name]
				if u == nil {
					// No class, or one that does not exist (or cannot be listed).
					provisioner := noProvisioner
					if name != "" {
						provisioner = unlisted
					}
					u = &StorageClassUsage{Name: name, Provisioner: provisioner}
					byClass[name] = u
				}
				// A raw block volume has no filesystem: the kubelet reports
				// zeros for it, which are not its usage.
				if pvc.Spec.VolumeMode == nil || *pvc.Spec.VolumeMode != corev1.PersistentVolumeBlock {
					claimClass[pvc.Namespace+"/"+pvc.Name] = u
				}
				addClaim(u, pvc)
			})
		if err != nil {
			return StorageSummary{}, c.apiError(clusterID, conn, err)
		}
	}

	if err := c.addPoolCapacity(ctx, clusterID, conn, byClass, &out); err != nil {
		return StorageSummary{}, err
	}

	if len(claimClass) > 0 {
		out.UsageError, err = c.addUsage(ctx, clusterID, conn, scopes, func(claim string, v VolumeUsage) {
			// The kubelet reports every namespace's claims.
			if claimClass[claim] != nil {
				out.Volumes[claim] = v
			}
		})
		if err != nil {
			return StorageSummary{}, err
		}
	}
	for claim, v := range out.Volumes {
		u := claimClass[claim]
		addSaturating(&u.UsedBytes, v.UsedBytes)
		addSaturating(&u.UsedCapacityBytes, v.CapacityBytes)
		u.UsedClaims++
	}

	for _, u := range byClass {
		out.Classes = append(out.Classes, *u)
	}
	slices.SortFunc(out.Classes, func(a, b StorageClassUsage) int {
		return cmp.Or(cmp.Compare(a.Provisioner, b.Provisioner), cmp.Compare(a.Name, b.Name))
	})
	return out, nil
}

// addSaturating adds the non-negative n to sum, stopping at the largest int64:
// shared filesystems such as EFS report about 8 EiB for every volume.
func addSaturating(sum *int64, n int64) {
	if *sum += n; *sum < 0 {
		*sum = math.MaxInt64
	}
}

func addClaim(u *StorageClassUsage, pvc *corev1.PersistentVolumeClaim) {
	u.Claims++
	if q, ok := pvc.Spec.Resources.Requests[corev1.ResourceStorage]; ok {
		addSaturating(&u.RequestedBytes, q.Value())
	}
	switch pvc.Status.Phase {
	case corev1.ClaimBound:
		u.Bound++
		if q, ok := pvc.Status.Capacity[corev1.ResourceStorage]; ok {
			addSaturating(&u.CapacityBytes, q.Value())
		}
	case corev1.ClaimLost:
		u.Lost++
	default:
		u.Pending++
	}
}

// addPoolCapacity adds the free capacity CSI drivers publish. A cluster that
// does not serve CSIStorageCapacity reports none; a refused or failed read is
// noted. Only a rejected credential is an error.
func (c *Core) addPoolCapacity(ctx context.Context, clusterID string, conn *cluster.Conn, byClass map[string]*StorageClassUsage, out *StorageSummary) error {
	caps, err := conn.Kube.StorageV1().CSIStorageCapacities("").List(ctx, metav1.ListOptions{})
	switch {
	case apierrors.IsNotFound(err):
		return nil
	case apierrors.IsForbidden(err):
		out.Notices = append(out.Notices, "No permission to list CSIStorageCapacity: pool free capacity is unknown")
		return nil
	case err != nil:
		ae := c.apiError(clusterID, conn, err)
		if ae.Code == apierr.AuthExpired {
			return ae
		}
		out.Notices = append(out.Notices, "Pool capacity could not be read: "+ae.Message)
		return nil
	}
	for i := range caps.Items {
		cs := &caps.Items[i]
		u := byClass[cs.StorageClassName]
		if u == nil || cs.Capacity == nil {
			continue
		}
		// One object per topology segment: the pool is their sum.
		u.PoolReported = true
		addSaturating(&u.PoolBytes, cs.Capacity.Value())
	}
	return nil
}

// addUsage calls add with the usage of the claims mounted in scopes and says
// why some is missing ("" when none is). Only a rejected user credential is an
// error.
func (c *Core) addUsage(ctx context.Context, clusterID string, conn *cluster.Conn, scopes []string, add func(claim string, v VolumeUsage)) (string, error) {
	if rejected, _ := c.statsRejected.Load(clusterID); rejected == conn {
		return usageRejected, nil
	}
	nodes, refused, err := c.nodesMountingClaims(ctx, clusterID, conn, scopes)
	switch {
	case apierrors.IsForbidden(err):
		return usageNeedsPods, nil
	case err != nil:
		ae := c.apiError(clusterID, conn, err)
		if ae.Code == apierr.AuthExpired {
			return "", ae
		}
		return "Volume usage is unavailable: " + ae.Message, nil
	}
	var problems []string
	if len(refused) == len(scopes) {
		return usageNeedsPods, nil
	}
	if len(refused) > 0 {
		problems = append(problems, "No permission to list pods in "+strings.Join(refused, ", ")+": usage of their claims is unknown")
	}
	if len(nodes) > 0 {
		notReady, err := c.notReadyNodes(ctx, clusterID, conn)
		if err != nil {
			return "", err
		}
		if p := c.volumeStats(ctx, clusterID, conn, nodes, notReady, add); p != "" {
			problems = append(problems, p)
		}
	}
	return strings.Join(problems, "; "), nil
}

// nodesMountingClaims lists the nodes running a non-terminal pod of scopes
// that mounts a claim: only their kubelets report claim usage. A namespace
// whose pods may not be listed is returned in refused.
func (c *Core) nodesMountingClaims(ctx context.Context, clusterID string, conn *cluster.Conn, scopes []string) (nodes, refused []string, err error) {
	for _, scope := range scopes {
		err := c.eachPod(ctx, clusterID, conn, scope, func(p *corev1.Pod) {
			if p.Spec.NodeName != "" && !terminal(p) && slices.ContainsFunc(p.Spec.Volumes, mountsClaim) {
				nodes = append(nodes, p.Spec.NodeName)
			}
		})
		switch {
		case apierrors.IsForbidden(err) && scope != "":
			refused = append(refused, scope)
		case err != nil:
			return nil, nil, err
		}
	}
	slices.Sort(nodes)
	return slices.Compact(nodes), refused, nil
}

// notReadyNodes names the nodes that are not Ready: their kubelets would only
// time out. Nodes that cannot be listed are all taken to be ready.
func (c *Core) notReadyNodes(ctx context.Context, clusterID string, conn *cluster.Conn) (map[string]bool, error) {
	notReady := map[string]bool{}
	err := eachListed(ctx, c, clusterID, nodesGVR, "",
		func(ctx context.Context, opts metav1.ListOptions) (runtime.Object, error) {
			return conn.Kube.CoreV1().Nodes().List(ctx, opts)
		},
		func(n *corev1.Node) {
			if !nodeReady(n) {
				notReady[n.Name] = true
			}
		})
	if err != nil {
		if ae := c.apiError(clusterID, conn, err); ae.Code == apierr.AuthExpired {
			return nil, ae
		}
	}
	return notReady, nil
}

// mountsClaim covers generic ephemeral volumes, which are claims too.
func mountsClaim(v corev1.Volume) bool {
	return v.PersistentVolumeClaim != nil || v.Ephemeral != nil
}

// nodeStatsFunc fetches one node's kubelet stats summary.
type nodeStatsFunc func(ctx context.Context, conn *cluster.Conn, node string) ([]byte, error)

// kubeletStats GETs stats/summary through the API server's node proxy, which
// needs "get" on nodes/proxy. Spar uses that permission for nothing else.
func kubeletStats(ctx context.Context, conn *cluster.Conn, node string) ([]byte, error) {
	body, err := conn.Kube.CoreV1().RESTClient().Get().
		Resource("nodes").Name(node).SubResource("proxy").Suffix("stats/summary").Stream(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = body.Close() }()
	return readStats(body)
}

// readStats reads one stats reply of at most maxStatsBytes, consuming no more
// than one byte past that.
func readStats(r io.Reader) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(r, maxStatsBytes+1))
	if err == nil && len(raw) > maxStatsBytes {
		err = errors.New("kubelet stats reply is too large")
	}
	return raw, err
}

// proxyRefused reports the API server's own refusal of the node proxy. A
// kubelet's 403 passes through it as a body that is not a Status, which
// client-go marks as an unexpected response.
func proxyRefused(err error) bool {
	var status *apierrors.StatusError
	return apierrors.IsForbidden(err) && errors.As(err, &status) &&
		status.ErrStatus.Details != nil && status.ErrStatus.Details.Kind == "nodes" &&
		!apierrors.HasStatusCause(err, metav1.CauseTypeUnexpectedServerResponse)
}

// kubeletSummary is the part of the kubelet's /stats/summary that is read.
type kubeletSummary struct {
	Pods []struct {
		Volume []struct {
			PVCRef *struct {
				Name      string `json:"name"`
				Namespace string `json:"namespace"`
			} `json:"pvcRef"`
			UsedBytes      *uint64 `json:"usedBytes"`
			CapacityBytes  *uint64 `json:"capacityBytes"`
			AvailableBytes uint64  `json:"availableBytes"`
			InodesUsed     uint64  `json:"inodesUsed"`
			Inodes         uint64  `json:"inodes"`
		} `json:"volume"`
	} `json:"pods"`
}

// volumeStats calls add with the usage of every claim the nodes report, and
// says why some is missing ("" when none is). At most statsConcurrency nodes
// are asked at once, and none that is notReady. A refusal by the API server,
// or an unauthorized reply, stops the remaining calls; any other failure only
// leaves that node out. add is never called concurrently.
//
// An unauthorized reply is remembered for conn: client-go runs an exec
// credential plugin again on every 401, so polling on would do that without a
// user action (ADR 0008). It is not passed to apiError: a 401 from a kubelet
// behind the proxy says nothing about the user's credential.
func (c *Core) volumeStats(ctx context.Context, clusterID string, conn *cluster.Conn, nodes []string, notReady map[string]bool, add func(claim string, v VolumeUsage)) string {
	var (
		mu       sync.Mutex
		wg       sync.WaitGroup
		denied   atomic.Bool
		rejected atomic.Bool
		failed   []string
		slots    = make(chan struct{}, statsConcurrency)
	)
	for _, node := range nodes {
		if notReady[node] {
			mu.Lock()
			failed = append(failed, node)
			mu.Unlock()
			continue
		}
		slots <- struct{}{}
		if denied.Load() || rejected.Load() {
			break
		}
		wg.Go(func() {
			defer func() { <-slots }()
			nctx, cancel := context.WithTimeout(ctx, statsTimeout)
			defer cancel()
			raw, err := c.nodeStats(nctx, conn, node)
			var s kubeletSummary
			if err == nil {
				err = json.Unmarshal(raw, &s)
			}
			mu.Lock()
			defer mu.Unlock()
			switch {
			case apierrors.IsUnauthorized(err):
				rejected.Store(true)
				c.statsRejected.Store(clusterID, conn)
			case proxyRefused(err):
				denied.Store(true)
			case err != nil:
				failed = append(failed, node)
			}
			if err != nil {
				return
			}
			for _, p := range s.Pods {
				for _, v := range p.Volume {
					if v.PVCRef == nil || v.UsedBytes == nil || v.CapacityBytes == nil || *v.CapacityBytes == 0 {
						continue
					}
					used, capacity := *v.UsedBytes, *v.CapacityBytes
					if used > math.MaxInt64 || capacity > math.MaxInt64 || v.AvailableBytes > math.MaxInt64 ||
						v.InodesUsed > math.MaxInt64 || v.Inodes > math.MaxInt64 {
						continue
					}
					add(v.PVCRef.Namespace+"/"+v.PVCRef.Name, VolumeUsage{
						UsedBytes: int64(used), CapacityBytes: int64(capacity), AvailableBytes: int64(v.AvailableBytes),
						InodesUsed: int64(v.InodesUsed), Inodes: int64(v.Inodes),
					})
				}
			}
		})
	}
	wg.Wait()
	switch {
	case rejected.Load():
		return usageRejected
	case denied.Load():
		return usageNeedsProxy
	case len(failed) > 0:
		slices.Sort(failed)
		named := strings.Join(failed[:min(len(failed), maxNamedNodes)], ", ")
		if len(failed) > maxNamedNodes {
			named += ", …"
		}
		return fmt.Sprintf("%d of %d nodes did not report volume usage (%s)", len(failed), len(nodes), named)
	}
	return ""
}
