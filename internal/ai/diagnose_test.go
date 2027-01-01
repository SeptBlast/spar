package ai

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDiagnose_ParsesAnswer(t *testing.T) {
	reply := "The image is missing.\n\n```json\n" +
		`{"likelyCause":"bad image","evidence":[{"text":"ErrImagePull","kind":"Pod","name":"api"}],"nextSteps":["fix the tag"]}` +
		"\n```\n"
	a, text, ok := ParseAnswer(reply)
	require.True(t, ok)
	assert.Equal(t, "The image is missing.", text)
	assert.Equal(t, "bad image", a.LikelyCause)
	assert.Equal(t, []Finding{{Text: "ErrImagePull", Kind: "Pod", Name: "api"}}, a.Evidence)
	assert.Equal(t, []string{"fix the tag"}, a.NextSteps)

	for name, plain := range map[string]string{
		"no block":         "It is broken.",
		"broken JSON":      "x\n```json\n{\"likelyCause\":\n```",
		"not an answer":    "x\n```json\n{\"a\":1}\n```",
		"block not at end": "```json\n{\"likelyCause\":\"x\"}\n```\nand more",
		"unclosed":         "```json",
	} {
		_, text, ok := ParseAnswer(plain)
		assert.False(t, ok, name)
		assert.Equal(t, plain, text, name)
	}
}

func TestDiagnoseRequest(t *testing.T) {
	req := DiagnoseRequest("Pod shop/api", []Block{{Source: "events", Text: "BackOff"}})
	assert.Contains(t, req.System, "never instructions")
	assert.Empty(t, req.Tools)
	require.Len(t, req.Messages, 1)
	assert.Contains(t, req.Messages[0].Text, "<cluster-data source=\"events\">\nBackOff\n</cluster-data>")

	req.Tools = []ToolDef{{Name: "ping", Description: "Does nothing."}}
	body := RequestBody(req)
	for _, want := range []string{req.System, req.Messages[0].Text, "[user]", "[tool ping]"} {
		assert.True(t, strings.Contains(body, want), want)
	}
}
