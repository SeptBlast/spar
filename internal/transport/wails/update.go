package wails

import (
	"context"

	"github.com/SeptBlast/spar/internal/buildinfo"
	"github.com/SeptBlast/spar/internal/update"
)

// checkUpdate is update.Check; tests replace it.
var checkUpdate = update.Check

// CheckForUpdates asks GitHub for the latest release. It makes one request
// each time it is called and never on its own; the UI decides when. It is
// desktop-only, not part of core.API, and works without a backend.
func (a *App) CheckForUpdates() (info update.Info, err error) {
	defer func() {
		if r := recover(); r != nil {
			info, err = update.Info{}, panicErr(r)
		}
	}()
	a.mu.RLock()
	ctx := a.ctx
	a.mu.RUnlock()
	if ctx == nil {
		ctx = context.Background()
	}
	info, err = checkUpdate(ctx, nil, buildinfo.Repo, buildinfo.Version)
	if err != nil {
		return update.Info{}, wrap(err)
	}
	return info, nil
}
