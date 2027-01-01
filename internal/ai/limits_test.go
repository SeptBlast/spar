package ai

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Log lines are written by anyone who can reach the application: none may make
// redaction quadratic.
func TestRedact_Linear(t *testing.T) {
	if raceEnabled {
		t.Skip("timing is not meaningful under the race detector")
	}
	const size = 1 << 20
	var nested strings.Builder
	for i := 0; nested.Len() < size; i++ {
		nested.WriteString(strings.Repeat(" ", i%200) + "secret:\n")
	}
	repeat := func(s string) string { return strings.Repeat(s, size/len(s)) }
	for name, input := range map[string]string{
		"references":     repeat("token: {name: x} "),
		"masked":         repeat("token:[REDACTED] a:b "),
		"masked passwd":  repeat("password:[REDACTED] a:b "),
		"nested lines":   nested.String(),
		"nested flow":    repeat("secret: {"),
		"nested keys":    repeat("secret: "),
		"closed nesting": strings.Repeat("secret: {name: ", size/32) + strings.Repeat("}", size/32),
		"escapes":        repeat(`token="\`),
		"quotes":         repeat(`password: "`),
		"tags":           repeat("<password>"),
	} {
		start := time.Now()
		Redact(input, nil)
		took := time.Since(start)
		t.Log(name, took)
		assert.Less(t, took, 1500*time.Millisecond, name)
	}
}

func TestReadTail_Cap(t *testing.T) {
	r := &countingReader{r: repeat('x')}
	tail, dropped, short := readTail(context.Background(), r, 2*maxLogScan)
	assert.Len(t, tail, maxLogScan)
	assert.False(t, dropped)
	assert.True(t, short, "a capped read is marked")
	assert.Equal(t, maxLogScan, r.n)
}

// A cut through a match of the user's pattern must not leave part of it.
func TestBuildContext_UserPatternAtACut(t *testing.T) {
	extra := []*regexp.Regexp{regexp.MustCompile(`ACME-\d{8}`)}
	at := func(limit int) string {
		return strings.Repeat("y", limit-6) + " ACME-12345678" + strings.Repeat("z", 100)
	}
	for name, data := range map[string]map[string]any{
		"value": {"f": at(maxValueBytes)},
		"key":   {at(maxLineBytes): "v"},
	} {
		obj := object(map[string]any{"kind": "ConfigMap", "data": data})
		got := wrapped(build(t, Evidence{Spec: obj}, 100_000, extra))
		assert.Contains(t, got, "yyyy", name)
		assert.NotContains(t, got, "ACME", name)
	}
}

// Whatever runs out of budget, nothing of lower priority follows.
func TestBuildContext_NothingFollowsAnExhaustedBudget(t *testing.T) {
	spec := object(map[string]any{"kind": "Pod"})
	secretLines := strings.Repeat("password="+strings.Repeat("x", 1000)+"\n", 100)

	// The log's tail is cut to the budget, yet redacts to something small.
	blocks := build(t, Evidence{Logs: []ContainerLogs{{Container: "a", Log: strings.NewReader(secretLines)}}, Spec: spec}, 1000, nil)
	assert.Equal(t, []string{"logs a"}, sources(blocks))

	// The first container's share is too small for a block.
	blocks = build(t, Evidence{Logs: []ContainerLogs{
		{Container: "a", Log: strings.NewReader("one")}, {Container: "b", Log: strings.NewReader("two")},
	}, Spec: spec}, 50, nil)
	assert.Equal(t, []string{"logs b"}, sources(blocks))

	// The object is pruned to the budget, yet the user's pattern shrinks it.
	status := map[string]any{}
	for i := range 2000 {
		status[fmt.Sprintf("k%04d", i)] = "vvvvvvvv"
	}
	obj := object(map[string]any{"kind": "Pod", "status": status})
	blocks = build(t, Evidence{Status: obj, Spec: spec}, 1000, []*regexp.Regexp{regexp.MustCompile(`(?s)k0001: .*`)})
	require.Equal(t, []string{"status Pod "}, sources(blocks))
	assert.True(t, blocks[0].Truncated)
}
