package helm_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/helm"
	"github.com/SeptBlast/spar/internal/helm/helmtest"
)

const chartDir = "../../test/testdata/charts/spar-test"

func codeOf(t *testing.T, err error) apierr.Code {
	t.Helper()
	var ae *apierr.Error
	require.True(t, errors.As(err, &ae), "not an apierr: %v", err)
	return ae.Code
}

func TestRepositories(t *testing.T) {
	srv := helmtest.Repo(t, chartDir, "0.1.0", "0.2.0")
	dir := filepath.Join(t.TempDir(), "helm")
	s := helm.NewStore(dir)

	require.NoError(t, s.AddRepo(helm.RepoSpec{Name: "local", URL: srv.URL, Username: "u", Password: "p"}))
	assert.Equal(t, apierr.Conflict, codeOf(t, s.AddRepo(helm.RepoSpec{Name: "local", URL: srv.URL})))

	st, err := os.Stat(dir)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), st.Mode().Perm())
	st, err = os.Stat(filepath.Join(dir, "repositories.yaml"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), st.Mode().Perm(), "it holds credentials")

	repos, err := s.Repos()
	require.NoError(t, err)
	require.Len(t, repos, 1)
	assert.Equal(t, "u", repos[0].Username)
	assert.False(t, repos[0].Updated.IsZero())

	info, err := s.ChartInfo(helm.ChartRef{Chart: "local/spar-test"})
	require.NoError(t, err)
	assert.Equal(t, "0.2.0", info.Version)
	assert.Equal(t, []string{"0.2.0", "0.1.0"}, info.Versions)
	assert.Contains(t, info.Readme, "# spar-test")
	assert.Contains(t, info.Values, "# Pods of the Deployment.")

	require.NoError(t, s.UpdateRepos(nil))
	assert.Equal(t, apierr.NotFound, codeOf(t, s.UpdateRepos([]string{"nope"})))

	// Search reads the cached index only.
	srv.Close()
	found, err := s.Search("TESTING")
	require.NoError(t, err)
	require.Len(t, found, 1)
	assert.Equal(t, "0.2.0", found[0].Version)
	none, err := s.Search("absent")
	require.NoError(t, err)
	assert.Empty(t, none)
	assert.Equal(t, apierr.Unreachable, codeOf(t, s.UpdateRepos(nil)))

	require.NoError(t, s.RemoveRepo("local"))
	found, err = s.Search("")
	require.NoError(t, err)
	assert.Empty(t, found)
	assert.Equal(t, apierr.NotFound, codeOf(t, s.RemoveRepo("local")))
}

func TestAddRepoRefuses(t *testing.T) {
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("<html>not an index</html>"))
	}))
	t.Cleanup(bad.Close)
	s := helm.NewStore(t.TempDir())
	for name, spec := range map[string]helm.RepoSpec{
		"bad index":     {Name: "a", URL: bad.URL},
		"file URL":      {Name: "a", URL: "file:///tmp"},
		"OCI URL":       {Name: "a", URL: "oci://example.com/charts"},
		"URL with auth": {Name: "a", URL: "https://u:p@example.com"},
		"path as name":  {Name: "../a", URL: bad.URL},
	} {
		assert.Equal(t, apierr.Invalid, codeOf(t, s.AddRepo(spec)), name)
	}
	repos, err := s.Repos()
	require.NoError(t, err)
	assert.Empty(t, repos)
}

func TestLoadChartTakesOnlyRepositoryAndOCIRefs(t *testing.T) {
	s := helm.NewStore(t.TempDir())
	for _, ref := range []string{chartDir, "/tmp/chart.tgz", "https://example.com/c.tgz", "oci://u:p@example.com/c"} {
		_, err := s.Fetch(helm.ChartRef{Chart: ref})
		assert.Equal(t, apierr.Invalid, codeOf(t, err), ref)
	}
	_, err := s.Fetch(helm.ChartRef{Chart: "unknown/chart"})
	assert.Equal(t, apierr.NotFound, codeOf(t, err))
}

// A library chart can be read about, not installed.
func TestLibraryChartInfo(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "lib")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	for name, content := range map[string]string{
		"Chart.yaml":  "apiVersion: v2\nname: lib\nversion: 0.1.0\ntype: library\n",
		"values.yaml": "a: 1\n",
		"README.md":   "# lib\n",
	} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600))
	}
	s := helm.NewStore(t.TempDir())
	require.NoError(t, s.AddRepo(helm.RepoSpec{Name: "local", URL: helmtest.Repo(t, dir, "0.1.0").URL}))

	info, err := s.ChartInfo(helm.ChartRef{Chart: "local/lib"})
	require.NoError(t, err)
	assert.Equal(t, "0.1.0", info.Version)
	assert.Equal(t, "# lib\n", info.Readme)
	assert.Equal(t, "a: 1\n", info.Values)
	assert.Equal(t, []string{"0.1.0"}, info.Versions)

	archive, err := s.Fetch(helm.ChartRef{Chart: "local/lib"})
	require.NoError(t, err)
	_, err = archive.Load()
	assert.Equal(t, apierr.Invalid, codeOf(t, err))
	assert.ErrorContains(t, err, "library charts cannot be installed")
}
