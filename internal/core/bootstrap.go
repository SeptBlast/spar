package core

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/audit"
	"github.com/SeptBlast/spar/internal/cache"
	"github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/config"
	"github.com/SeptBlast/spar/internal/event"
	"github.com/SeptBlast/spar/internal/ops"
	"github.com/SeptBlast/spar/internal/resources"
)

const (
	watchListEnv    = "KUBE_FEATURE_WatchListClient"
	shutdownTimeout = 5 * time.Second
)

// Bootstrap builds a Core with production defaults from ~/.spar (or
// $SPAR_HOME) and starts the kubeconfig watcher. The returned func shuts
// everything down and is safe to call more than once.
func Bootstrap(ctx context.Context, emit event.Emitter) (*Core, func(), error) {
	// Must precede any client construction: client-go reads it once. The
	// informer cache still syncs with LIST unless cache.Options.WatchList
	// is set (watch streams are not compressed; see Task 27).
	if _, set := os.LookupEnv(watchListEnv); !set {
		if err := os.Setenv(watchListEnv, "true"); err != nil {
			return nil, nil, apierr.New(apierr.Internal, "set %s: %v", watchListEnv, err)
		}
	}
	if emit == nil {
		emit = func(event.Event) {}
	}
	dir, err := config.Dir() // creates the directory with mode 0700
	if err != nil {
		return nil, nil, apierr.As(err)
	}
	cfg, err := config.Load(dir)
	if err != nil {
		return nil, nil, apierr.As(err)
	}
	logger, err := audit.NewFileLogger(filepath.Join(dir, "audit.jsonl"))
	if err != nil {
		return nil, nil, apierr.New(apierr.Internal, "open audit log: %v", err)
	}

	sources := EffectiveSources(cfg.Kubeconfigs)
	clusters := cluster.NewManager(cfg, sources, emit, cluster.ManagerOptions{})
	// Called under cache.Manager's mutex: Get only, never Connect.
	informers := cache.NewManager(func(id string) (*cluster.Conn, bool) { return clusters.Get(id) }, cache.Options{
		Grace: time.Duration(cfg.InformerGraceSeconds) * time.Second, // zero: the default
		// A 401 (or exec plugin failure) moves the cluster to auth_expired
		// and Core's disconnect hook stops its informers. Never retried
		// unattended: the user reconnects explicitly.
		OnAuthError: func(id string, conn *cluster.Conn, err error) { clusters.MarkAuthExpired(id, conn, err.Error()) },
		// RBAC denies one resource: the cluster stays connected but is
		// degraded (spec §4.7), only while that connection is current.
		OnForbidden: func(id string, conn *cluster.Conn, gvr resources.GVR, _ error) {
			if cur, ok := clusters.Get(id); ok && cur == conn {
				clusters.MarkDegraded(id, "access denied to "+gvr.Resource+" (RBAC)")
			}
		},
	})
	c := New(Deps{
		Config:    cfg,
		ConfigDir: dir,
		Clusters:  clusters,
		Cache:     informers,
		Sessions:  ops.NewRegistry(emit),
		Audit:     logger,
		Emit:      emit,
	})

	wctx, stopWatch := context.WithCancel(ctx)
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		if err := clusters.Watch(wctx); err != nil && !errors.Is(err, context.Canceled) {
			slog.Warn("core: kubeconfig watcher stopped", "err", err)
		}
	}()

	shutdown := sync.OnceFunc(func() {
		stopWatch()
		<-watched
		c.Shutdown(shutdownTimeout)
		if err := logger.Close(); err != nil {
			slog.Error("core: close audit log", "err", err)
		}
	})
	return c, shutdown, nil
}
