//go:build darwin && cgo

package ai

import (
	"crypto/rand"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A real round trip through the login Keychain, under a throwaway name.
func TestKeychainRoundTrip(t *testing.T) {
	store := NewKeychain()
	name := "spar-test-" + rand.Text()
	t.Cleanup(func() { assert.NoError(t, store.Set(name, "")) })

	got, err := store.Get(name)
	require.NoError(t, err)
	assert.Empty(t, got)
	require.NoError(t, store.Set(name, "first"))
	require.NoError(t, store.Set(name, "second"), "an existing item is updated")
	got, err = store.Get(name)
	require.NoError(t, err)
	assert.Equal(t, "second", got)
	require.NoError(t, store.Set(name, ""))
	got, err = store.Get(name)
	require.NoError(t, err)
	assert.Empty(t, got)
	require.NoError(t, store.Set(name, ""), "deleting a missing item is not an error")
}
