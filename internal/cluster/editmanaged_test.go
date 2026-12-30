package cluster

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/config"
)

// M3: EditManaged holds the edit lock, writes nothing on a refused edit and
// backs a changed file up.
func TestEditManaged(t *testing.T) {
	m := NewManager(&config.Config{}, nil, nil, ManagerOptions{})
	t.Cleanup(m.Close)
	path := filepath.Join(t.TempDir(), "kubeconfigs", "eks.yaml")
	edit := func(name string, fail error) error {
		_, seen, err := ReadManaged(path)
		require.NoError(t, err)
		return m.EditManaged(map[string][]byte{path: seen}, func(cfgs map[string]*clientcmdapi.Config) error {
			assert.False(t, m.editMu.TryLock(), "a rename cannot fall between read and write")
			cfgs[path].Contexts[name] = &clientcmdapi.Context{Cluster: "c", AuthInfo: "u"}
			return fail
		})
	}
	refused := errors.New("declined")
	require.ErrorIs(t, edit("a", refused), refused)
	_, err := os.Stat(filepath.Dir(path))
	require.True(t, os.IsNotExist(err))

	require.NoError(t, edit("a", nil))
	st, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), st.Mode().Perm())
	st, err = os.Stat(filepath.Dir(path))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), st.Mode().Perm())
	require.NoError(t, edit("a", nil))
	backups, err := filepath.Glob(path + ".bak.*")
	require.NoError(t, err)
	assert.Empty(t, backups, "an unchanged file is not rewritten")
	require.NoError(t, edit("b", nil))
	backups, err = filepath.Glob(path + ".bak.*")
	require.NoError(t, err)
	assert.Len(t, backups, 1)

	// Content other than what the caller saw is left alone.
	_, stale, err := ReadManaged(path)
	require.NoError(t, err)
	require.NoError(t, edit("c", nil))
	now, err := os.ReadFile(path)
	require.NoError(t, err)
	for _, seen := range [][]byte{stale, nil} {
		err = m.EditManaged(map[string][]byte{path: seen}, func(map[string]*clientcmdapi.Config) error {
			t.Error("edit must not run")
			return nil
		})
		var ae *apierr.Error
		require.ErrorAs(t, err, &ae)
		assert.Equal(t, apierr.Conflict, ae.Code)
	}
	after, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, now, after)
}
