package core

import (
	"context"
	"errors"
	"fmt"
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

// Options are the parts of a Core only the host application can provide.
type Options struct {
	// Confirm is Deps.Confirm.
	Confirm func(title, message string) bool
}

// Bootstrap builds a Core with production defaults from ~/.spar (or
// $SPAR_HOME) and starts the kubeconfig watcher. The returned func shuts
// everything down and is safe to call more than once. A config.yaml that does
// not parse is copied aside and defaults are used; a "config-error" event and
// Settings.ConfigError say so. Lesser problems are logged and reported in
// Settings.ConfigWarnings.
func Bootstrap(ctx context.Context, emit event.Emitter, opts Options) (*Core, func(), error) {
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
	cfg, configError, err := loadConfig(dir)
	if err != nil {
		return nil, nil, apierr.As(err)
	}
	for _, w := range cfg.Warnings() {
		slog.Warn("core: config.yaml", "warning", w)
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
		// Sustained network failures: the cached rows stay, marked stale.
		OnUnreachable: func(id string, conn *cluster.Conn, err error) { clusters.MarkUnreachable(id, conn, err.Error()) },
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
		Confirm:   opts.Confirm,

		ConfigError: configError,
	})
	if configError != "" {
		// Usually sent before the UI listens; Settings.ConfigError persists.
		emit(event.Event{Type: "config-error", Error: apierr.New(apierr.Invalid, "%s", configError)})
	}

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

// loadConfig is config.Load, except that a file that does not parse is copied
// to config.yaml.invalid-<timestamp> (mode 0600) and replaced by defaults,
// with a message saying so.
func loadConfig(dir string) (*config.Config, string, error) {
	cfg, lerr := config.Load(dir)
	if lerr == nil {
		return cfg, "", nil
	}
	if apierr.As(lerr).Code != apierr.Invalid {
		return nil, "", lerr
	}
	path := filepath.Join(dir, "config.yaml")
	b, err := os.ReadFile(path) //nolint:gosec // config.yaml under SPAR_HOME
	if err != nil {
		return nil, "", apierr.New(apierr.Internal, "read config: %v", err)
	}
	f, err := os.CreateTemp(dir, "config.yaml.invalid-"+time.Now().UTC().Format("20060102T150405Z")+"-*")
	if err != nil {
		return nil, "", apierr.New(apierr.Internal, "copy invalid config: %v", err)
	}
	_, err = f.Write(b) // CreateTemp made the file 0600
	if err := errors.Join(err, f.Close()); err != nil {
		return nil, "", apierr.New(apierr.Internal, "copy invalid config: %v", err)
	}
	msg := fmt.Sprintf("%s could not be read (%s). Defaults are in use, so cluster tags are not applied; a copy was kept at %s.",
		path, firstLine(apierr.As(lerr).Message), f.Name())
	slog.Error("core: " + msg)
	return &config.Config{}, msg, nil
}
