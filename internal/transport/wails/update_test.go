package wails

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/buildinfo"
	"github.com/SeptBlast/spar/internal/update"
)

func stubCheck(t *testing.T, f func(context.Context, *http.Client, string, string) (update.Info, error)) {
	t.Helper()
	orig := checkUpdate
	checkUpdate = f
	t.Cleanup(func() { checkUpdate = orig })
}

func TestCheckForUpdates(t *testing.T) {
	want := update.Info{Current: buildinfo.Version, Latest: "9.0.0", Newer: true}
	stubCheck(t, func(_ context.Context, _ *http.Client, repo, current string) (update.Info, error) {
		assert.Equal(t, buildinfo.Repo, repo)
		assert.Equal(t, buildinfo.Version, current)
		return want, nil
	})
	// The check needs no backend.
	got, err := NewWithAPI(nil).CheckForUpdates()
	require.NoError(t, err)
	assert.Equal(t, want, got)
}

func TestCheckForUpdatesErrorsAreJSON(t *testing.T) {
	tests := []struct {
		name  string
		check func(context.Context, *http.Client, string, string) (update.Info, error)
		code  apierr.Code
	}{
		{"error", func(context.Context, *http.Client, string, string) (update.Info, error) {
			return update.Info{Current: "x"}, apierr.New(apierr.Unreachable, "down")
		}, apierr.Unreachable},
		{"panic", func(context.Context, *http.Client, string, string) (update.Info, error) {
			panic("boom")
		}, apierr.Internal},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stubCheck(t, tt.check)
			got, err := NewWithAPI(nil).CheckForUpdates()
			require.Error(t, err)
			var ae apierr.Error
			require.NoError(t, json.Unmarshal([]byte(err.Error()), &ae))
			assert.Equal(t, tt.code, ae.Code)
			assert.Zero(t, got)
		})
	}
}
