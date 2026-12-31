package metrics

// SecretStore keeps the credentials of direct metrics URLs, one per account.
type SecretStore interface {
	// Get returns "" when the account has none.
	Get(account string) (string, error)
	// Set stores value for account; "" deletes it.
	Set(account, value string) error
}
