package ai

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

const keychainServiceName = "com.banmashushu.gode.ai"

// KeychainRef builds the settings KeyRef token for a preset stored in the OS keychain.
func KeychainRef(presetID string) string {
	id := strings.TrimSpace(presetID)
	if id == "" {
		return ""
	}
	return "keychain:" + id
}

// ResolveAPIKey resolves a config KeyRef into an actual bearer/API token:
//   - "" -> "", nil (keyless endpoints such as local Ollama)
//   - "$ENV_VAR" or "${ENV_VAR}" -> reads os.Getenv(ENV_VAR)
//   - "keychain:<account>" -> reads secret from OS keychain (macOS Keychain)
//   - anything else -> returned as-is (in-memory/test override)
func ResolveAPIKey(ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", nil
	}
	if strings.HasPrefix(ref, "$") {
		envName := strings.TrimPrefix(ref, "$")
		envName = strings.TrimPrefix(envName, "{")
		envName = strings.TrimSuffix(envName, "}")
		envName = strings.TrimSpace(envName)
		if envName == "" {
			return "", errors.New("empty environment variable reference")
		}
		val := strings.TrimSpace(os.Getenv(envName))
		if val == "" {
			return "", fmt.Errorf("环境变量 %s 未设置", envName)
		}
		return val, nil
	}
	if strings.HasPrefix(ref, "keychain:") {
		account := strings.TrimSpace(strings.TrimPrefix(ref, "keychain:"))
		if account == "" {
			return "", errors.New("empty keychain account")
		}
		return loadKeychainSecret(account)
	}
	return ref, nil
}

// SaveAPIKey stores secret in the OS keychain under account and returns the safe
// "keychain:<account>" reference token suitable for settings.json.
func SaveAPIKey(account, secret string) (string, error) {
	account = strings.TrimSpace(account)
	secret = strings.TrimSpace(secret)
	if account == "" {
		return "", errors.New("account is required")
	}
	if secret == "" {
		return "", errors.New("secret is empty")
	}
	if err := saveKeychainSecret(account, secret); err != nil {
		return "", err
	}
	return KeychainRef(account), nil
}

// DeleteAPIKey removes a stored credential from the OS keychain.
func DeleteAPIKey(account string) error {
	account = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(account), "keychain:"))
	if account == "" {
		return nil
	}
	return deleteKeychainSecret(account)
}

// HasAPIKey reports whether a KeyRef currently resolves to a non-empty secret.
func HasAPIKey(ref string) bool {
	if strings.TrimSpace(ref) == "" {
		return false
	}
	v, err := ResolveAPIKey(ref)
	return err == nil && strings.TrimSpace(v) != ""
}
