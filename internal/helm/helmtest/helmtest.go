// Package helmtest serves chart repositories to tests.
package helmtest

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"helm.sh/helm/v4/pkg/chart/v2/loader"
	chartutil "helm.sh/helm/v4/pkg/chart/v2/util"
	repo "helm.sh/helm/v4/pkg/repo/v1"
)

// Repo serves a chart repository holding the chart in chartDir packaged at
// each of versions. The server is closed when the test ends.
func Repo(t testing.TB, chartDir string, versions ...string) *httptest.Server {
	t.Helper()
	dir := t.TempDir()
	for _, v := range versions {
		c, err := loader.LoadDir(chartDir)
		if err != nil {
			t.Fatalf("load chart: %v", err)
		}
		c.Metadata.Version = v
		if _, err := chartutil.Save(c, dir); err != nil {
			t.Fatalf("package chart: %v", err)
		}
	}
	srv := httptest.NewServer(http.FileServer(http.Dir(dir)))
	t.Cleanup(srv.Close)
	index, err := repo.IndexDirectory(dir, srv.URL)
	if err != nil {
		t.Fatalf("index charts: %v", err)
	}
	if err := index.WriteFile(filepath.Join(dir, "index.yaml"), 0o600); err != nil {
		t.Fatalf("write index: %v", err)
	}
	return srv
}
