package cache

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestScopesCachesReviewsPerConnection(t *testing.T) {
	now := time.Unix(1000, 0)
	prev := reviews.now
	reviews.now = func() time.Time { return now }
	t.Cleanup(func() { reviews.now = prev })

	allowed := true
	c := ssarClient(func(string, string) bool { return allowed })
	scopes := func() error {
		_, err := Scopes(context.Background(), c, podsGVR, true, nil)
		return err
	}
	require.NoError(t, scopes())
	require.NoError(t, scopes())
	assert.Len(t, c.Actions(), 2, "list and watch asked once")

	allowed = false
	now = now.Add(ssarTTL - time.Second)
	require.NoError(t, scopes())
	now = now.Add(time.Second)
	require.Error(t, scopes(), "expired answers are asked again")

	// A new connection has a new client.
	other := ssarClient(func(string, string) bool { return true })
	_, err := Scopes(context.Background(), other, podsGVR, true, nil)
	require.NoError(t, err)
	assert.Len(t, other.Actions(), 2)
}
