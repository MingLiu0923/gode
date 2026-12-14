package ai

import "gode/internal/secrets"

// KeychainRef builds the settings KeyRef token for a preset stored in the OS keychain.
func KeychainRef(presetID string) string {
	return secrets.KeychainRef(presetID)
}

// ResolveAPIKey resolves a config KeyRef into an actual bearer/API token:
//   - "" -> "", nil (keyless endpoints such as local Ollama)
//   - "$ENV_VAR" or "${ENV_VAR}" -> reads os.Getenv(ENV_VAR)
//   - "keychain:<account>" -> reads secret from OS keychain (macOS Keychain)
//   - anything else -> returned as-is (in-memory/test override)
func ResolveAPIKey(ref string) (string, error) {
	return secrets.Resolve(secrets.ServiceAI, ref)
}

// SaveAPIKey stores secret in the OS keychain under account and returns the safe
// "keychain:<account>" reference token suitable for settings.json.
func SaveAPIKey(account, secret string) (string, error) {
	return secrets.Save(secrets.ServiceAI, account, secret)
}

// DeleteAPIKey removes a stored credential from the OS keychain.
func DeleteAPIKey(account string) error {
	return secrets.Delete(secrets.ServiceAI, account)
}

// HasAPIKey reports whether a KeyRef currently resolves to a non-empty secret.
func HasAPIKey(ref string) bool {
	return secrets.Has(secrets.ServiceAI, ref)
}
