package ai

import (
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func logBlock(t *testing.T, log io.Reader) Block {
	t.Helper()
	blocks := build(t, Evidence{Logs: []ContainerLogs{{Container: "api", Log: log}}}, 100_000, nil)
	require.Len(t, blocks, 1)
	return blocks[0]
}

func TestBuildContext_ShortReadDropsPartialLine(t *testing.T) {
	b := logBlock(t, io.MultiReader(strings.NewReader("boot ok\nconnecting postgres://app:hunter2"),
		iotest.ErrReader(errors.New("stream reset"))))
	assert.NotContains(t, b.Text, "hunter2")
	assert.Contains(t, b.Text, "boot ok")
	assert.True(t, b.Truncated)
}

func TestBuildContext_LineLimitMarksTruncated(t *testing.T) {
	b := logBlock(t, strings.NewReader(strings.Repeat("ok\n", maxLogLines+1)))
	assert.True(t, b.Truncated)
	assert.True(t, strings.HasPrefix(b.Text, truncatedMark+"\n"))
}

func TestRedact_MultilineNamedValue(t *testing.T) {
	for name, value := range map[string]string{
		"block":         "|\n    hunter2",
		"folded":        ">-\n    hunter2",
		"double quoted": "\"abc\n    hunter2\"",
		"single quoted": "'abc\n    hunter2'",
		"next line":     "\n    hunter2",
	} {
		t.Run(name, func(t *testing.T) {
			out := Redact("env:\n- name: DB_PASSWORD\n  value: "+value+"\n- name: MODE\n  value: fast\n", nil)
			assert.NotContains(t, out, "hunter2")
			assert.Contains(t, out, "value: fast")
		})
	}
}

func TestRedact_LongXMLElement(t *testing.T) {
	long := strings.Repeat("A", maxLineBytes) + "hunter2"
	for name, in := range map[string]string{
		"closed":      "<password>" + long + "</password> after",
		"cdata":       "<password><![CDATA[" + long + "]]></password> after",
		"unclosed":    "<password>" + long,
		"lines after": "<password>" + long + "\nmore\n</password>",
	} {
		t.Run(name, func(t *testing.T) {
			assert.NotContains(t, Redact(in, nil), "hunter2")
			assert.NotContains(t, logBlock(t, strings.NewReader(in+"\n")).Text, "hunter2")
		})
	}
	assert.Contains(t, Redact("<password>"+long+"</password> after", nil), "</password> after")
}

func TestBuildContext_ArgvAcrossCommandAndArgs(t *testing.T) {
	spec := object(map[string]any{
		"apiVersion": "v1", "kind": "Pod", "metadata": map[string]any{"name": "p"},
		"spec": map[string]any{"containers": []any{map[string]any{
			"name": "c", "command": []any{"redis-cli", "-a"}, "args": []any{"hunter2"},
		}}},
	})
	out := wrapped(build(t, Evidence{Spec: spec}, 100_000, nil))
	assert.NotContains(t, out, "hunter2")
	assert.Contains(t, out, "redis-cli")
}
