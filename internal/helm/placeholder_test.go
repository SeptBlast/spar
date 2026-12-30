package helm

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v4/pkg/action"
	ri "helm.sh/helm/v4/pkg/release"
	rcommon "helm.sh/helm/v4/pkg/release/common"
	release "helm.sh/helm/v4/pkg/release/v1"
	"helm.sh/helm/v4/pkg/storage"
	"helm.sh/helm/v4/pkg/storage/driver"
)

var errStorage = errors.New("storage failed")

// faulty is release storage with hooks: each may replace the call's outcome.
type faulty struct {
	driver.Driver
	create func(*release.Release) error
	update func(*release.Release) error
	get    func(key string) error
	// after runs once a write matching it has been stored.
	after func(*release.Release)
}

func (f *faulty) Create(key string, r ri.Releaser) error {
	if f.create != nil {
		if err := f.create(r.(*release.Release)); err != nil {
			return err
		}
	}
	return f.Driver.Create(key, r)
}

func (f *faulty) Update(key string, r ri.Releaser) error {
	if f.update != nil {
		if err := f.update(r.(*release.Release)); err != nil {
			return err
		}
	}
	err := f.Driver.Update(key, r)
	if f.after != nil {
		f.after(r.(*release.Release))
	}
	return err
}

func (f *faulty) Get(key string) (ri.Releaser, error) {
	if f.get != nil {
		if err := f.get(key); err != nil {
			return nil, err
		}
	}
	return f.Driver.Get(key)
}

func releaseOf(n int, status rcommon.Status, description string) *release.Release {
	return &release.Release{
		Name: "app", Version: n, Manifest: description,
		Info: &release.Info{Status: status, Description: description},
	}
}

// refused is a history of a replaced revision 1 and a refused revision 2.
func refused(t *testing.T) (*action.Configuration, *faulty, Snapshot) {
	t.Helper()
	f := &faulty{Driver: driver.NewMemory()}
	cfg := action.NewConfiguration()
	cfg.Releases = storage.Init(f)
	require.NoError(t, cfg.Releases.Create(releaseOf(1, rcommon.StatusDeployed, "old")))
	before, err := Before(cfg, "app")
	require.NoError(t, err)
	old := releaseOf(1, rcommon.StatusSuperseded, "old")
	require.NoError(t, cfg.Releases.Update(old))
	next := releaseOf(2, rcommon.StatusDeployed, "new")
	next.Labels = map[string]string{actionLabel: "abc"}
	require.NoError(t, cfg.Releases.Create(next))
	return cfg, f, before
}

// rows is each revision's status and manifest, oldest first.
func rows(t *testing.T, cfg *action.Configuration) []string {
	t.Helper()
	var out []string
	for n := 1; ; n++ {
		r, err := revision(cfg, "app", n)
		if errors.Is(err, driver.ErrReleaseNotFound) {
			return out
		}
		require.NoError(t, err)
		out = append(out, r.Info.Status.String()+" "+r.Manifest)
	}
}

func abandon(cfg *action.Configuration, before Snapshot) error {
	_, err := Abandon(cfg, "app", before, Own{Action: "abc"}, true, "stopped")
	return err
}

func TestRedeployMovesTheReplacedReleaseToTheRefusedRevision(t *testing.T) {
	cfg, _, before := refused(t)
	holds, err := Abandon(cfg, "app", before, Own{Action: "abc"}, true, "stopped")
	require.NoError(t, err)
	assert.Equal(t, 3, holds, "the refused release moved")
	assert.Equal(t, []string{"superseded old", "deployed old", "failed new"}, rows(t, cfg))
}

// Whatever fails, nothing stays pending and two revisions are never deployed.
func TestRedeployFailures(t *testing.T) {
	for name, tc := range map[string]struct {
		breaks func(*faulty)
		want   []string
	}{
		"the replaced revision cannot be read": {
			breaks: func(f *faulty) { f.get = func(string) error { return errStorage } },
			// rows() reads too: see below.
			want: []string{"superseded old", "failed new"},
		},
		"the placeholder cannot be created": {
			breaks: func(f *faulty) { f.create = func(*release.Release) error { return errStorage } },
			want:   []string{"superseded old", "failed new"},
		},
		"the restore cannot be written": {
			breaks: func(f *faulty) {
				f.update = func(r *release.Release) error {
					if r.Info.Status == rcommon.StatusDeployed {
						return errStorage
					}
					return nil
				}
			},
			want: []string{"superseded old", "failed new", "failed new"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			cfg, f, before := refused(t)
			tc.breaks(f)
			if f.get != nil {
				// Only the read of the replaced revision fails.
				f.get = func(key string) error {
					if key == "sh.helm.release.v1.app.v1" {
						return errStorage
					}
					return nil
				}
			}
			assert.ErrorIs(t, abandon(cfg, before), errStorage)
			f.get, f.create, f.update = nil, nil, nil
			assert.Equal(t, tc.want, rows(t, cfg))
		})
	}
}

// A revision still deployed beside the refused one is superseded first; when
// that fails, the refused one is not left deployed.
func TestRedeploySupersedesWhatIsStillDeployed(t *testing.T) {
	cfg, f, before := refused(t)
	require.NoError(t, cfg.Releases.Update(releaseOf(1, rcommon.StatusDeployed, "old")))
	f.update = func(r *release.Release) error {
		if r.Version == 1 {
			return errStorage
		}
		return nil
	}
	assert.ErrorIs(t, abandon(cfg, before), errStorage)
	// (The memory driver shares objects, so revision 1 shows the attempt.)
	assert.Equal(t, []string{"failed new", "failed new"}, rows(t, cfg)[1:])

	cfg, _, before = refused(t)
	require.NoError(t, cfg.Releases.Update(releaseOf(1, rcommon.StatusDeployed, "old")))
	require.NoError(t, abandon(cfg, before))
	assert.Equal(t, []string{"superseded old", "deployed old", "failed new"}, rows(t, cfg))
}

// A rollback of another client ignores the pending placeholder: the revision
// it creates takes the release back.
func TestRedeployYieldsToALaterRevision(t *testing.T) {
	cfg, f, before := refused(t)
	f.after = func(r *release.Release) {
		if r.Info.Status == rcommon.StatusDeployed && r.Version == 2 {
			f.after = nil
			require.NoError(t, cfg.Releases.Create(releaseOf(4, rcommon.StatusDeployed, "theirs")))
		}
	}
	require.NoError(t, abandon(cfg, before))
	r, err := revision(cfg, "app", 2)
	require.NoError(t, err)
	assert.Equal(t, rcommon.StatusSuperseded, r.Info.Status)
}

func TestReserve(t *testing.T) {
	setup := func(t *testing.T) (*action.Configuration, *faulty, State) {
		t.Helper()
		f := &faulty{Driver: driver.NewMemory()}
		cfg := action.NewConfiguration()
		cfg.Releases = storage.Init(f)
		require.NoError(t, cfg.Releases.Create(releaseOf(1, rcommon.StatusFailed, "old")))
		want, err := Latest(cfg, "app")
		require.NoError(t, err)
		return cfg, f, want
	}
	for _, untouched := range []bool{true, false} {
		cfg, _, want := setup(t)
		state, unhold, err := Reserve(cfg, "app", want)
		require.NoError(t, err)
		assert.Equal(t, 2, state.Revision)
		assert.True(t, state.Placeholder)
		assert.Equal(t, []string{"failed old", "pending-rollback old"}, rows(t, cfg))
		require.NoError(t, unhold(untouched))
		assert.Equal(t, []string{"failed old", "failed old"}, rows(t, cfg))
	}

	t.Run("an action that recorded an outcome or purged is left alone", func(t *testing.T) {
		cfg, f, want := setup(t)
		_, unhold, err := Reserve(cfg, "app", want)
		require.NoError(t, err)
		require.NoError(t, cfg.Releases.Update(releaseOf(2, rcommon.StatusUninstalled, "gone")))
		require.NoError(t, unhold(false))
		assert.Equal(t, []string{"failed old", "uninstalled gone"}, rows(t, cfg))
		_, err = cfg.Releases.Delete("app", 2)
		require.NoError(t, err)
		require.NoError(t, unhold(false))
		f.get = func(string) error { return errStorage }
		assert.ErrorIs(t, unhold(false), errStorage)
	})
	t.Run("moved", func(t *testing.T) {
		cfg, f, want := setup(t)
		other := want
		other.Status = "deployed"
		_, _, err := Reserve(cfg, "app", other)
		assert.ErrorIs(t, err, ErrMoved)
		_, _, err = Reserve(cfg, "gone", want)
		assert.ErrorIs(t, err, ErrMoved)
		f.create = func(*release.Release) error { return driver.ErrReleaseExists }
		_, _, err = Reserve(cfg, "app", want)
		assert.ErrorIs(t, err, ErrMoved)
	})
	t.Run("errors", func(t *testing.T) {
		cfg, f, want := setup(t)
		_, _, err := Reserve(cfg, "Bad_Name", want)
		assert.Error(t, err)
		f.create = func(*release.Release) error { return errStorage }
		_, _, err = Reserve(cfg, "app", want)
		assert.ErrorIs(t, err, errStorage)
		assert.Equal(t, []string{"failed old"}, rows(t, cfg))
	})
	t.Run("a create that stored and then failed", func(t *testing.T) {
		cfg, f, want := setup(t)
		f.create = func(r *release.Release) error {
			require.NoError(t, f.Driver.Create("sh.helm.release.v1.app.v2", r))
			return errStorage
		}
		_, _, err := Reserve(cfg, "app", want)
		assert.ErrorIs(t, err, errStorage)
		assert.Equal(t, []string{"failed old", "failed old"}, rows(t, cfg))
	})
}
