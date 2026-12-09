package core

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/discovery"

	"github.com/SeptBlast/spar/internal/cluster"
)

// discoveryTTL matches kubectl's discovery cache: aggregated APIs that are
// not CRDs (metrics.k8s.io and the like) are re-read at least this often.
const discoveryTTL = 6 * time.Hour

func shortHash(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// discoveryFor returns the discovery client for one load of id's types
// (spec §4.6). With a config dir and a synced CRD informer, the preferred
// resources are cached in <dir>/cache/discovery/<cluster>/<crd-set>.json. The
// file name is keyed by every CRD's uid and resourceVersion, so any CRD change,
// including one made while Spar was closed, reads fresh discovery. Older
// files of the cluster are removed. Otherwise it is the live client.
func (c *Core) discoveryFor(id string, conn *cluster.Conn, crds []*unstructured.Unstructured, watched bool) discovery.DiscoveryInterface {
	if c.dir == "" || !watched {
		return conn.Kube.Discovery()
	}
	keys := make([]string, 0, len(crds))
	for _, u := range crds {
		keys = append(keys, string(u.GetUID())+"@"+u.GetResourceVersion())
	}
	sort.Strings(keys)
	clusterDir := filepath.Join(c.dir, "cache", "discovery", shortHash(id, conn.REST.Host))
	leaf := shortHash(keys...) + ".json"
	if entries, err := os.ReadDir(clusterDir); err == nil {
		for _, e := range entries {
			if e.Name() != leaf {
				_ = os.Remove(filepath.Join(clusterDir, e.Name()))
			}
		}
	}
	return &diskDiscovery{DiscoveryInterface: conn.Kube.Discovery(), dir: clusterDir, file: filepath.Join(clusterDir, leaf)}
}

// diskDiscovery serves ServerPreferredResources from a file younger than
// discoveryTTL, else from the server, saving a complete answer (one with no
// failed groups) for next time. Everything else goes to the live client.
type diskDiscovery struct {
	discovery.DiscoveryInterface
	dir, file string
}

func (d *diskDiscovery) ServerPreferredResources() ([]*metav1.APIResourceList, error) {
	if st, err := os.Stat(d.file); err == nil && time.Since(st.ModTime()) < discoveryTTL {
		if b, err := os.ReadFile(d.file); err == nil {
			var lists []*metav1.APIResourceList
			if json.Unmarshal(b, &lists) == nil && len(lists) > 0 {
				return lists, nil
			}
		}
	}
	lists, err := d.DiscoveryInterface.ServerPreferredResources()
	if err != nil {
		return lists, err
	}
	if b, merr := json.Marshal(lists); merr == nil {
		// Temp file then rename: a crash never leaves a half-written cache.
		tmp := d.file + ".tmp"
		werr := os.MkdirAll(d.dir, 0o700)
		if werr == nil {
			werr = os.WriteFile(tmp, b, 0o600)
		}
		if werr == nil {
			werr = os.Rename(tmp, d.file)
		}
		if werr != nil {
			slog.Warn("discovery cache not saved", "err", werr)
		}
	}
	return lists, nil
}
