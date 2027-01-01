package ai

// KeyStore keeps the API keys of providers, one per provider name.
type KeyStore interface {
	// Get returns "" when the provider has none.
	Get(name string) (string, error)
	// Set stores value for name; "" deletes it.
	Set(name, value string) error
}
