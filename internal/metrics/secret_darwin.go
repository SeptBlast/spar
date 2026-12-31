//go:build darwin && cgo

package metrics

import (
	"errors"
	"fmt"

	"github.com/keybase/go-keychain"
)

// secretService names Spar's metrics credentials in the Keychain.
const secretService = "dev.spar.metrics" //nolint:gosec // a Keychain service name, not a credential

// keychainStore keeps secrets as generic passwords in the login Keychain,
// through the Security framework: they never appear in a process's arguments.
type keychainStore struct{}

// NewKeychain is the macOS Keychain.
func NewKeychain() SecretStore { return keychainStore{} }

func (keychainStore) Get(account string) (string, error) {
	b, err := keychain.GetGenericPassword(secretService, account, "", "")
	if err != nil {
		return "", fmt.Errorf("keychain: %w", err)
	}
	return string(b), nil
}

func (keychainStore) Set(account, value string) error {
	var err error
	if value == "" {
		err = keychain.DeleteGenericPasswordItem(secretService, account)
		if errors.Is(err, keychain.ErrorItemNotFound) {
			return nil
		}
	} else {
		item := keychain.NewGenericPassword(secretService, account, "Spar metrics: "+account, []byte(value), "")
		item.SetSynchronizable(keychain.SynchronizableNo)
		err = keychain.AddItem(item)
		if errors.Is(err, keychain.ErrorDuplicateItem) {
			query := keychain.NewItem()
			query.SetSecClass(keychain.SecClassGenericPassword)
			query.SetService(secretService)
			query.SetAccount(account)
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
