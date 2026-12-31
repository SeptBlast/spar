//go:build darwin && cgo

package metrics

import (
	"crypto/rand"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A real round trip through the login Keychain, under a throwaway account.
func TestKeychainRoundTrip(t *testing.T) {
	store := NewKeychain()
	account := "spar-test-" + rand.Text()
	t.Cleanup(func() { assert.NoError(t, store.Set(account, "")) })

	got, err := store.Get(account)
	require.NoError(t, err)
	assert.Empty(t, got)
	require.NoError(t, store.Set(account, "first"))
	require.NoError(t, store.Set(account, "second"), "an existing item is updated")
	got, err = store.Get(account)
	require.NoError(t, err)
	assert.Equal(t, "second", got)
	require.NoError(t, store.Set(account, ""))
	got, err = store.Get(account)
	require.NoError(t, err)
	assert.Empty(t, got)
	require.NoError(t, store.Set(account, ""), "deleting a missing item is not an error")
}
