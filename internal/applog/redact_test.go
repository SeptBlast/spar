package applog

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// Without a host, what looks like userinfo is parsed as path and would survive.
func TestSafeRefSchemeWithoutHost(t *testing.T) {
	for _, ref := range []string{"https:/user:hunter2@prom.example", "https:///user:hunter2@prom.example"} {
		assert.Equal(t, "unreadable", SafeRef(ref), ref)
	}
	for _, ref := range []string{"file:///tmp/chart.tgz", "repo/chart", "oci://registry.example/chart"} {
		assert.Equal(t, ref, SafeRef(ref))
	}
}
