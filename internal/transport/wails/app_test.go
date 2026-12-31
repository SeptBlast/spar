package wails

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/config"
	"github.com/SeptBlast/spar/internal/core"
	"github.com/SeptBlast/spar/internal/event"
)

// stubAPI implements core.API; unimplemented methods panic via the nil
// embedded interface, so a test only touches what it overrides.
type stubAPI struct {
	core.API
	connectErr error
	gotID      string
	gotCtx     context.Context
}

func (s *stubAPI) ConnectCluster(ctx context.Context, id string) error {
	s.gotCtx, s.gotID = ctx, id
	return s.connectErr
}

func (s *stubAPI) ListClusters(ctx context.Context) ([]cluster.Info, error) {
	return nil, errors.New("plain failure")
}

type ctxKey struct{}

func TestAppErrorsAreJSON(t *testing.T) {
	ctx := context.WithValue(context.Background(), ctxKey{}, "wails")
	stub := &stubAPI{connectErr: apierr.New(apierr.Forbidden, "no access to %s", "c1")}
	a := NewWithAPI(stub)
	a.Startup(ctx)

	err := a.ConnectCluster("c1")
	if err == nil {
		t.Fatal("expected error")
	}
	var got apierr.Error
	if jerr := json.Unmarshal([]byte(err.Error()), &got); jerr != nil {
		t.Fatalf("error is not JSON: %q: %v", err.Error(), jerr)
	}
	if got.Code != apierr.Forbidden || got.Message != "no access to c1" {
		t.Fatalf("got %+v", got)
	}
	if stub.gotID != "c1" || stub.gotCtx.Value(ctxKey{}) != "wails" {
		t.Fatalf("api not called with a child of the startup ctx and the id: %q", stub.gotID)
	}
	// The returned error must be a plain error, not the *apierr.Error, so
	// Wails rejects with exactly the JSON string.
	var ae *apierr.Error
	if errors.As(err, &ae) {
		t.Fatal("returned error should not unwrap to *apierr.Error")
	}
}

func TestAppNonAPIErrorsBecomeInternalJSON(t *testing.T) {
	a := NewWithAPI(&stubAPI{})
	a.Startup(context.Background())
	_, err := a.ListClusters()
	var got apierr.Error
	if jerr := json.Unmarshal([]byte(err.Error()), &got); jerr != nil {
		t.Fatalf("error is not JSON: %v", jerr)
	}
	if got.Code != apierr.Internal || got.Message != "plain failure" {
		t.Fatalf("got %+v", got)
	}
}

func TestAppNotStartedIsInternal(t *testing.T) {
	a := NewWithAPI(nil)
	err := a.ConnectCluster("x")
	var got apierr.Error
	if err == nil || json.Unmarshal([]byte(err.Error()), &got) != nil || got.Code != apierr.Internal {
		t.Fatalf("got %v", err)
	}
}

func TestAppSuccessReturnsNil(t *testing.T) {
	a := NewWithAPI(&stubAPI{})
	a.Startup(context.Background())
	if err := a.ConnectCluster("ok"); err != nil {
		t.Fatalf("got %v", err)
	}
}

// hangingAPI blocks until the call context ends.
type hangingAPI struct{ core.API }

func (hangingAPI) ConnectCluster(ctx context.Context, _ string) error {
	<-ctx.Done()
	return apierr.FromK8s(ctx.Err())
}

func (hangingAPI) ListClusters(ctx context.Context) ([]cluster.Info, error) {
	<-ctx.Done()
	return nil, apierr.FromK8s(ctx.Err())
}

func TestBoundCallsTimeOut(t *testing.T) {
	orig := callTimeout
	callTimeout = 10 * time.Millisecond
	t.Cleanup(func() { callTimeout = orig })
	a := NewWithAPI(hangingAPI{})
	a.Startup(context.Background())

	for name, call := range map[string]func() error{
		"error only":  func() error { return a.ConnectCluster("c") },
		"with result": func() error { _, err := a.ListClusters(); return err },
	} {
		t.Run(name, func(t *testing.T) {
			err := call()
			var got apierr.Error
			require.Error(t, err)
			require.NoError(t, json.Unmarshal([]byte(err.Error()), &got))
			assert.Equal(t, apierr.Unreachable, got.Code)
		})
	}
}

func TestBootstrapConfirmShowsNativeDialog(t *testing.T) {
	ctx := context.WithValue(context.Background(), ctxKey{}, "wails")
	for _, tt := range []struct {
		name   string
		button string
		err    error
		want   bool
	}{
		{"continue", "Continue", nil, true},
		{"cancel", "Cancel", nil, false},
		{"dismissed", "", nil, false},
		{"dialog failed", "Continue", errors.New("no window"), false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			orig := messageDialog
			t.Cleanup(func() { messageDialog = orig })
			var shown runtime.MessageDialogOptions
			messageDialog = func(c context.Context, o runtime.MessageDialogOptions) (string, error) {
				assert.Equal(t, ctx, c)
				shown = o
				return tt.button, tt.err
			}
			var opts core.Options
			a := New(func(_ context.Context, _ event.Emitter, o core.Options) (core.API, func(), error) {
				opts = o
				return &stubAPI{}, func() {}, nil
			})
			a.Startup(ctx)

			assert.Equal(t, tt.want, opts.Confirm("Title", "Message"))
			assert.Equal(t, "Title", shown.Title)
			assert.Equal(t, "Message", shown.Message)
			assert.Equal(t, "Cancel", shown.DefaultButton)
			assert.Equal(t, []string{"Cancel", "Continue"}, shown.Buttons)
		})
	}
}

func TestSaveTextFileSanitizesDefaultName(t *testing.T) {
	long := strings.Repeat("a", 300)
	for _, tt := range []struct{ in, want string }{
		{"web-0_app.v1.log", "web-0_app.v1.log"},
		{"../../etc/pa ss\x00wd", "_.._etc_pa_ss_wd"},
		{`a\b:c*é.log`, "a_b_c__.log"},
		{"", "spar.log"},
		{"..", "spar.log"},
		{".hidden.log", "hidden.log"},
		{long + ".log", long[:maxFileName-4] + ".log"},
		{"a." + long, ("a." + long)[:maxFileName]},
	} {
		var got runtime.SaveDialogOptions
		a := startedWithSaveDialog(t, func(o runtime.SaveDialogOptions) (string, error) {
			got = o
			return "", nil
		})
		_, err := a.SaveTextFile(tt.in, "x")
		require.NoError(t, err)
		assert.Equal(t, tt.want, got.DefaultFilename, "input %q", tt.in)
		assert.True(t, got.CanCreateDirectories)
		assert.Equal(t, []runtime.FileFilter{{DisplayName: "Log files", Pattern: "*.log;*.txt"}}, got.Filters)
	}
}

func TestSaveTextFileCancelSavesNothing(t *testing.T) {
	a := startedWithSaveDialog(t, func(runtime.SaveDialogOptions) (string, error) { return "", nil })
	saved, err := a.SaveTextFile("a.log", "x")
	require.NoError(t, err)
	assert.False(t, saved)
}

func TestSaveTextFileWritesPrivateFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "out.log")
	// Overwriting a world-readable file must tighten its mode.
	require.NoError(t, os.WriteFile(path, []byte("old content, longer than new"), 0o644))
	a := startedWithSaveDialog(t, func(runtime.SaveDialogOptions) (string, error) { return path, nil })

	saved, err := a.SaveTextFile("out.log", "one\ntwo\n")
	require.NoError(t, err)
	assert.True(t, saved)
	got, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "one\ntwo\n", string(got))
	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Len(t, entries, 1, "no temp file left behind")
}

func TestSaveTextFileFailures(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "taken")
	require.NoError(t, os.Mkdir(target, 0o700))
	for _, tt := range []struct {
		name   string
		dialog func(runtime.SaveDialogOptions) (string, error)
	}{
		{"dialog error", func(runtime.SaveDialogOptions) (string, error) { return "", errors.New("no window") }},
		{"dialog panic", func(runtime.SaveDialogOptions) (string, error) { panic("boom") }},
		{"rename fails", func(runtime.SaveDialogOptions) (string, error) { return target, nil }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			a := startedWithSaveDialog(t, tt.dialog)
			saved, err := a.SaveTextFile("a.log", "x")
			assert.False(t, saved)
			require.Error(t, err)
			var got apierr.Error
			require.NoError(t, json.Unmarshal([]byte(err.Error()), &got))
			assert.Equal(t, apierr.Internal, got.Code)
		})
	}
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Len(t, entries, 1, "no temp file left behind")
}

func TestSaveTextFileSizeCap(t *testing.T) {
	orig := maxSaveBytes
	maxSaveBytes = 4
	t.Cleanup(func() { maxSaveBytes = orig })
	path := filepath.Join(t.TempDir(), "out.log")
	shown := 0
	a := startedWithSaveDialog(t, func(runtime.SaveDialogOptions) (string, error) {
		shown++
		return path, nil
	})

	saved, err := a.SaveTextFile("a.log", "12345")
	assert.False(t, saved)
	require.Error(t, err)
	var got apierr.Error
	require.NoError(t, json.Unmarshal([]byte(err.Error()), &got))
	assert.Equal(t, apierr.Invalid, got.Code)
	assert.Zero(t, shown, "no dialog for content that cannot be saved")

	saved, err = a.SaveTextFile("a.log", "1234")
	require.NoError(t, err)
	assert.True(t, saved)
}

// startedWithSaveDialog returns a started App whose save dialog is dialog.
func startedWithSaveDialog(t *testing.T, dialog func(runtime.SaveDialogOptions) (string, error)) *App {
	t.Helper()
	ctx := context.WithValue(context.Background(), ctxKey{}, "wails")
	orig := saveFileDialog
	t.Cleanup(func() { saveFileDialog = orig })
	saveFileDialog = func(c context.Context, o runtime.SaveDialogOptions) (string, error) {
		assert.Equal(t, ctx, c)
		return dialog(o)
	}
	a := NewWithAPI(&stubAPI{})
	a.Startup(ctx)
	return a
}

// transportOnly lists the exported App methods that are deliberately not
// core.API methods: the Wails lifecycle hooks and desktop-only features.
// Everything bound is reachable from the webview, so additions need review.
var transportOnly = []string{
	"AcknowledgeCrash", "CheckForUpdates", "DiagnosticsInfo", "OpenLogsFolder",
	"SaveTextFile", "Shutdown", "Startup",
}

func TestAppBindsNothingBeyondAPIAndAllowlist(t *testing.T) {
	apiT := reflect.TypeFor[core.API]()
	appT := reflect.TypeFor[*App]()
	var extra []string
	for i := range appT.NumMethod() {
		name := appT.Method(i).Name
		if _, ok := apiT.MethodByName(name); !ok {
			extra = append(extra, name)
		}
	}
	assert.ElementsMatch(t, transportOnly, extra)
}

// Every core.API method is bound with the same name and arguments minus ctx.
func TestAppBindsEveryAPIMethod(t *testing.T) {
	apiT := reflect.TypeFor[core.API]()
	appT := reflect.TypeFor[*App]()
	ctxT := reflect.TypeFor[context.Context]()
	for i := range apiT.NumMethod() {
		m := apiT.Method(i)
		am, ok := appT.MethodByName(m.Name)
		if !ok {
			t.Errorf("App lacks %s", m.Name)
			continue
		}
		if m.Type.NumIn() == 0 || m.Type.In(0) != ctxT {
			t.Fatalf("%s: first arg is not context", m.Name)
		}
		// am.Type includes the receiver at In(0).
		if am.Type.NumIn() != m.Type.NumIn() {
			t.Errorf("%s: arg count %d, want %d", m.Name, am.Type.NumIn()-1, m.Type.NumIn()-1)
			continue
		}
		for j := 1; j < m.Type.NumIn(); j++ {
			if am.Type.In(j) != m.Type.In(j) {
				t.Errorf("%s: arg %d is %v, want %v", m.Name, j, am.Type.In(j), m.Type.In(j))
			}
		}
		if am.Type.NumOut() != m.Type.NumOut() {
			t.Errorf("%s: result count differs", m.Name)
			continue
		}
		for j := range m.Type.NumOut() {
			if am.Type.Out(j) != m.Type.Out(j) {
				t.Errorf("%s: result %d is %v, want %v", m.Name, j, am.Type.Out(j), m.Type.Out(j))
			}
		}
	}
}

func TestEmitterSendsOnSparEventChannel(t *testing.T) {
	type call struct {
		ctx  context.Context
		name string
		data []any
	}
	var calls []call
	orig := eventsEmit
	eventsEmit = func(ctx context.Context, name string, data ...any) {
		calls = append(calls, call{ctx, name, data})
	}
	t.Cleanup(func() { eventsEmit = orig })

	ctx := context.Background()
	var emit event.Emitter
	a := New(func(_ context.Context, e event.Emitter, _ core.Options) (core.API, func(), error) {
		emit = e
		return &stubAPI{}, func() {}, nil
	})
	a.Startup(ctx)
	ev := event.Event{Type: "cluster-state"}
	emit(ev)
	if len(calls) != 1 || calls[0].name != "spar:event" || calls[0].ctx != ctx {
		t.Fatalf("calls = %+v", calls)
	}
	if got, ok := calls[0].data[0].(event.Event); !ok || got.Type != "cluster-state" {
		t.Fatalf("payload = %#v", calls[0].data)
	}
}

func TestShutdownRunsBootstrapCleanupOnce(t *testing.T) {
	n := 0
	a := New(func(context.Context, event.Emitter, core.Options) (core.API, func(), error) {
		return &stubAPI{}, func() { n++ }, nil
	})
	a.Startup(context.Background())
	a.Shutdown(context.Background())
	a.Shutdown(context.Background())
	if n != 1 {
		t.Fatalf("cleanup ran %d times", n)
	}
}

func TestStartupBootstrapFailureSurfacesOnCalls(t *testing.T) {
	a := New(func(context.Context, event.Emitter, core.Options) (core.API, func(), error) {
		return nil, nil, apierr.New(apierr.Internal, "config broken")
	})
	a.Startup(context.Background())
	err := a.ConnectCluster("x")
	var got apierr.Error
	if err == nil || json.Unmarshal([]byte(err.Error()), &got) != nil || got.Message != "config broken" {
		t.Fatalf("got %v", err)
	}
}

// A panicking backend method must still reject with the JSON error contract.
func TestAppPanicIsInternalJSON(t *testing.T) {
	a := NewWithAPI(&stubAPI{}) // Debug is unimplemented: nil interface panics
	a.Startup(context.Background())
	_, err := a.Debug()
	if err == nil {
		t.Fatal("expected error from panicking method")
	}
	var got apierr.Error
	if jerr := json.Unmarshal([]byte(err.Error()), &got); jerr != nil {
		t.Fatalf("error is not JSON: %q: %v", err.Error(), jerr)
	}
	if got.Code != apierr.Internal {
		t.Fatalf("got %+v", got)
	}
	// call0 path too.
	if err := a.Unsubscribe("s"); err == nil || json.Unmarshal([]byte(err.Error()), &got) != nil || got.Code != apierr.Internal {
		t.Fatalf("call0 panic: %v", err)
	}
}

func TestEmitterNoopAfterShutdown(t *testing.T) {
	n := 0
	orig := eventsEmit
	eventsEmit = func(context.Context, string, ...any) { n++ }
	t.Cleanup(func() { eventsEmit = orig })

	var emit event.Emitter
	a := New(func(_ context.Context, e event.Emitter, _ core.Options) (core.API, func(), error) {
		emit = e
		// Backend shutdown may still emit (e.g. session-closed).
		return &stubAPI{}, func() { emit(event.Event{Type: "session-closed"}) }, nil
	})
	a.Startup(context.Background())
	emit(event.Event{Type: "cluster-state"})
	a.Shutdown(context.Background())
	emit(event.Event{Type: "cluster-state"})
	if n != 1 {
		t.Fatalf("emitted %d events, want 1 (none after Shutdown)", n)
	}
}

func (s *stubAPI) MetricsSource(_ context.Context, id string) (core.MetricsSourceStatus, error) {
	return core.MetricsSourceStatus{Endpoint: "status:" + id}, nil
}

func (s *stubAPI) GPUMetrics(_ context.Context, id, node string) (core.GPUMetricsResult, error) {
	return core.GPUMetricsResult{GPUs: []core.GPUStat{{Node: id + "/" + node}}}, nil
}

func (s *stubAPI) TestMetricsSource(_ context.Context, id string, src config.MetricsSource, secret string) (core.MetricsSourceStatus, error) {
	return core.MetricsSourceStatus{Endpoint: "test:" + id + ":" + src.URL + ":" + secret}, nil
}

func (s *stubAPI) SetMetricsSecret(_ context.Context, id, secret string, expect core.MetricsSecretTarget) error {
	s.gotID = id + ":" + secret + ":" + expect.File + ":" + expect.Context + ":" + expect.Origin
	return nil
}

func TestAppPassesGPUMetricsArguments(t *testing.T) {
	a := NewWithAPI(&stubAPI{})
	a.Startup(context.Background())
	got, err := a.GPUMetrics("c1", "n1")
	require.NoError(t, err)
	assert.Equal(t, "c1/n1", got.GPUs[0].Node)
}

func TestAppPassesMetricsSourceArguments(t *testing.T) {
	stub := &stubAPI{}
	a := NewWithAPI(stub)
	a.Startup(context.Background())

	st, err := a.MetricsSource("c1")
	require.NoError(t, err)
	assert.Equal(t, "status:c1", st.Endpoint)
	st, err = a.TestMetricsSource("c1", config.MetricsSource{URL: "u"}, "s")
	require.NoError(t, err)
	assert.Equal(t, "test:c1:u:s", st.Endpoint)
	require.NoError(t, a.SetMetricsSecret("c1", "s", core.MetricsSecretTarget{File: "f", Context: "x", Origin: "o"}))
	assert.Equal(t, "c1:s:f:x:o", stub.gotID)
}
