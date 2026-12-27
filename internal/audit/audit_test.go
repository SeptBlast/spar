package audit

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRecordAppendsJSONL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	l, err := NewFileLogger(path)
	if err != nil {
		t.Fatalf("NewFileLogger: %v", err)
	}
	t.Cleanup(func() { _ = l.Close() })

	e1 := Entry{TS: time.Date(2026, 10, 20, 1, 2, 3, 0, time.UTC), User: "alice", Cluster: "c1", Verb: "apply", Group: "apps", Version: "v1", Resource: "deployments", Namespace: "default", Name: "web", Result: "ok"}
	e2 := Entry{TS: time.Date(2026, 10, 20, 1, 2, 4, 0, time.UTC), User: "alice", Cluster: "c1", Verb: "exec", Version: "v1", Resource: "pods", Namespace: "default", Name: "web-0", Result: "error", Error: "boom"}
	if err := l.Record(e1); err != nil {
		t.Fatalf("Record e1: %v", err)
	}
	if err := l.Record(e2); err != nil {
		t.Fatalf("Record e2: %v", err)
	}
	if err := l.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	got := readLines(t, path)
	if len(got) != 2 {
		t.Fatalf("want 2 lines, got %d: %q", len(got), got)
	}
	var first, second Entry
	if err := json.Unmarshal([]byte(got[0]), &first); err != nil {
		t.Fatalf("line 1 not JSON: %v", err)
	}
	if err := json.Unmarshal([]byte(got[1]), &second); err != nil {
		t.Fatalf("line 2 not JSON: %v", err)
	}
	if first.Name != "web" || first.Verb != "apply" || !first.TS.Equal(e1.TS) {
		t.Errorf("line 1 mismatch: %+v", first)
	}
	if second.Error != "boom" || second.Result != "error" {
		t.Errorf("line 2 mismatch: %+v", second)
	}
}

func TestFileMode0600(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	l, err := NewFileLogger(path)
	if err != nil {
		t.Fatalf("NewFileLogger: %v", err)
	}
	t.Cleanup(func() { _ = l.Close() })

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Errorf("mode = %o, want 600", mode)
	}
}

func TestConcurrentRecordsNotInterleaved(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	l, err := NewFileLogger(path)
	if err != nil {
		t.Fatalf("NewFileLogger: %v", err)
	}
	t.Cleanup(func() { _ = l.Close() })

	var wg sync.WaitGroup
	errs := make(chan error, 100)
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs <- l.Record(Entry{User: "u", Verb: "apply", Name: "obj", Namespace: "ns", Result: "ok", Version: "v1", Resource: "configmaps", Group: "", Cluster: "c", TS: time.Now().UTC()})
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("Record: %v", err)
		}
	}
	if err := l.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	lines := readLines(t, path)
	if len(lines) != 100 {
		t.Fatalf("want 100 lines, got %d", len(lines))
	}
	for i, line := range lines {
		var e Entry
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatalf("line %d not valid JSON: %v", i, err)
		}
	}
}

func TestRotatesAndKeepsFiveBackups(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	l, err := NewFileLogger(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = l.Close() })
	l.maxSize = 1 // every entry after the first rotates

	for i := range 9 {
		require.NoError(t, l.Record(Entry{Name: strconv.Itoa(i)}))
	}
	name := func(p string) string {
		lines := readLines(t, p)
		require.Len(t, lines, 1, p)
		var e Entry
		require.NoError(t, json.Unmarshal([]byte(lines[0]), &e))
		st, err := os.Stat(p)
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o600), st.Mode().Perm(), p)
		return e.Name
	}
	assert.Equal(t, "8", name(path))
	for i := 1; i <= 5; i++ {
		assert.Equal(t, strconv.Itoa(8-i), name(path+"."+strconv.Itoa(i)))
	}
	assert.NoFileExists(t, path+".6")
}

func TestRotationCountsExistingSize(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	require.NoError(t, os.WriteFile(path, make([]byte, maxFileSize), 0o600))
	l, err := NewFileLogger(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = l.Close() })
	require.NoError(t, l.Record(Entry{Name: "new"}))
	st, err := os.Stat(path + ".1")
	require.NoError(t, err)
	assert.EqualValues(t, maxFileSize, st.Size())
	assert.Len(t, readLines(t, path), 1)
}

func readLines(t *testing.T, path string) []string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = f.Close() })
	var lines []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		lines = append(lines, sc.Text())
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("scan: %v", err)
	}
	return lines
}
