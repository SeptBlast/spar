//go:build !darwin || !cgo

package ai

import "errors"

type noKeychain struct{}

// NewKeychain reports that there is no Keychain: Spar ships for macOS, and
// other platforms only build and test it.
func NewKeychain() KeyStore { return noKeychain{} }

func (noKeychain) Get(string) (string, error) { return "", nil }

func (noKeychain) Set(_, value string) error {
	if value == "" {
		return nil
	}
	return errors.New("storing an API key needs the macOS Keychain")
}
