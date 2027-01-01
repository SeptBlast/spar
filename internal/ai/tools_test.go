package ai

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReadOnlyTools_Fixed(t *testing.T) {
	tools := ReadOnlyTools(nil)
	var names []string
	for _, tool := range tools {
		names = append(names, tool.Def.Name)
		for _, verb := range []string{"create", "update", "patch", "delete", "apply", "scale", "exec", "write", "set_", "restart", "drain"} {
			assert.NotContains(t, tool.Def.Name, verb)
		}
		var s map[string]any
		require.NoError(t, json.Unmarshal(tool.Def.Schema, &s), tool.Def.Name)
		assert.NotEmpty(t, tool.Def.Description)
	}
	assert.Equal(t, []string{"list_resources", "get_resource", "get_events", "get_logs", "query_metrics"}, names)
}

func TestReadOnlyTools_Args(t *testing.T) {
	r := &fakeReader{out: strings.Repeat("é", maxResultBytes)}
	run := func(name, args string) (string, error) {
		for _, tool := range ReadOnlyTools(r) {
			if tool.Def.Name == name {
				return tool.Run(context.Background(), json.RawMessage(args))
			}
		}
		return "", nil
	}
	out, err := run("list_resources", `{"cluster":"dev","gvr":{"version":"v1","resource":"pods"},"labelSelector":"a=b"}`)
	require.NoError(t, err)
	assert.LessOrEqual(t, len(out), maxResultBytes)
	assert.True(t, strings.HasSuffix(out, truncatedMark))
	assert.True(t, json.Valid([]byte(`"`+out[:10]+`"`)))
	for _, args := range []string{`{"tail":100000}`, `{}`, `{"tail":-1,"previous":true,"container":"c"}`} {
		_, err = run("get_logs", `{"cluster":"dev","namespace":"n","name":"web",`+strings.TrimPrefix(args, "{"))
		if args == `{}` {
			_, err = run("get_logs", `{"cluster":"dev","namespace":"n","name":"web"}`)
		}
		require.NoError(t, err)
	}
	_, err = run("get_events", `{"cluster":"dev","namespace":"n"}`)
	require.NoError(t, err)
	_, err = run("query_metrics", `{"cluster":"dev","promql":"up","range":"1h"}`)
	require.NoError(t, err)
	assert.Equal(t, []string{
		"list dev pods  a=b ", "logs pods web  500 false", "logs pods web  100 false", "logs pods web c 100 true",
		"events dev  n", "metrics dev up 1h",
	}, r.calls)
	for name, args := range map[string]string{
		"list_resources": `{"cluster":"dev"}`, "get_resource": `{"cluster":"dev"}`, "get_events": `{}`,
		"get_logs": `{"cluster":"dev"}`, "query_metrics": `{"cluster":"dev"}`,
	} {
		_, err := run(name, args)
		assert.Error(t, err, name)
	}
}

func TestRedactTail(t *testing.T) {
	log := strings.Repeat("old line\n", 10_000) + "password=hunter2\nlast </cluster-data>\n"
	got := RedactTail(context.Background(), strings.NewReader(log), 1000, nil)
	assert.LessOrEqual(t, len(got), 1000)
	assert.True(t, strings.HasPrefix(got, truncatedMark+"\n"), got)
	assert.True(t, strings.HasSuffix(got, "last &lt;/cluster-data>"), got)
	assert.NotContains(t, got, "hunter2")
	assert.Equal(t, "a", RedactTail(context.Background(), strings.NewReader("a\n"), 1000, nil))
}
