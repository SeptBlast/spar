//go:build darwin && cgo

package ai

import (
	"errors"
	"fmt"

	"github.com/keybase/go-keychain"
)

// keyService names Spar's AI provider keys in the Keychain.
const keyService = "dev.spar.ai" //nolint:gosec // a Keychain service name, not a credential

// keychainStore keeps secrets as generic passwords in the login Keychain,
// through the Security framework: they never appear in a process's arguments.
type keychainStore struct{}

// NewKeychain is the macOS Keychain.
func NewKeychain() KeyStore { return keychainStore{} }

func (keychainStore) Get(name string) (string, error) {
	b, err := keychain.GetGenericPassword(keyService, name, "", "")
	if err != nil {
		return "", fmt.Errorf("keychain: %w", err)
	}
	return string(b), nil
}

func (keychainStore) Set(name, value string) error {
	var err error
	if value == "" {
		err = keychain.DeleteGenericPasswordItem(keyService, name)
		if errors.Is(err, keychain.ErrorItemNotFound) {
			return nil
		}
	} else {
		item := keychain.NewGenericPassword(keyService, name, "Spar AI: "+name, []byte(value), "")
		item.SetSynchronizable(keychain.SynchronizableNo)
		err = keychain.AddItem(item)
		if errors.Is(err, keychain.ErrorDuplicateItem) {
			query := keychain.NewItem()
			query.SetSecClass(keychain.SecClassGenericPassword)
			query.SetService(keyService)
			query.SetAccount(name)
			update := keychain.NewItem()
			update.SetData([]byte(value))
			err = keychain.UpdateItem(query, update)
		}
	}
	if err != nil {
		return fmt.Errorf("keychain: %w", err)
	}
	return nil
}
