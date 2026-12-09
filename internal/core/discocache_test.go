package core

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/discovery"
)

type countingDiscovery struct {
	discovery.DiscoveryInterface
	calls int
}

func (c *countingDiscovery) ServerPreferredResources() ([]*metav1.APIResourceList, error) {
	c.calls++
	return []*metav1.APIResourceList{{GroupVersion: "v1", APIResources: []metav1.APIResource{{Name: "pods", Kind: "Pod", Namespaced: true}}}}, nil
}

func TestDiskDiscoveryCachesUntilTTL(t *testing.T) {
	dir := t.TempDir()
	live := &countingDiscovery{}
	d := &diskDiscovery{DiscoveryInterface: live, dir: dir, file: filepath.Join(dir, "x.json")}

	first, err := d.ServerPreferredResources()
	require.NoError(t, err)
	again, err := d.ServerPreferredResources()
	require.NoError(t, err)
	assert.Equal(t, 1, live.calls, "second load comes from disk")
	assert.Equal(t, first, again)
	st, err := os.Stat(d.file)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), st.Mode().Perm())

	old := time.Now().Add(-discoveryTTL - time.Minute)
	require.NoError(t, os.Chtimes(d.file, old, old))
	_, err = d.ServerPreferredResources()
	require.NoError(t, err)
	assert.Equal(t, 2, live.calls, "an expired file is re-read from the server")
}
