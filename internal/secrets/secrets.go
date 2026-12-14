// Package secrets provides cross-platform secret resolution and OS-keychain
// storage shared by Gode's AI backends, plugin system, and private registries.
// Secrets are never written in plaintext to settings.json; callers persist
// either an environment variable reference ("$ENV_VAR" / "${ENV_VAR}") or a
// keychain reference ("keychain:<account>").
package secrets

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
)

const (
	// ServiceAI is the keychain service namespace used by built-in AI presets.
	ServiceAI = "com.banmashushu.gode.ai"
	// ServicePlugins is the keychain service namespace used by plugins and private registries.
	ServicePlugins = "com.banmashushu.gode.plugins"
	// ServiceGit is the keychain service namespace used by Git/PR hosting credentials.
	ServiceGit = "com.banmashushu.gode.git"
)

// Backend abstracts OS-level secret storage for testing and cross-platform support.
type Backend interface {
	Save(service, account, secret string) error
	Load(service, account string) (string, error)
	Delete(service, account string) error
}

var (
	backendMu      sync.RWMutex
	defaultBackend Backend = platformBackend{}
)

// SetBackendForTest replaces the process-wide secret backend during unit tests
// and returns a restore function.
func SetBackendForTest(b Backend) func() {
	backendMu.Lock()
	prev := defaultBackend
	if b == nil {
		defaultBackend = platformBackend{}
	} else {
		defaultBackend = b
	}
	backendMu.Unlock()
	return func() {
		backendMu.Lock()
		defaultBackend = prev
		backendMu.Unlock()
	}
}

func currentBackend() Backend {
	backendMu.RLock()
	b := defaultBackend
	backendMu.RUnlock()
	return b
}

// KeychainRef builds the safe reference token stored in settings.json.
func KeychainRef(account string) string {
	id := strings.TrimSpace(account)
	if id == "" {
		return ""
	}
	return "keychain:" + id
}

// PluginAccount returns the canonical keychain account key for a plugin secret field.
func PluginAccount(pluginID, field string) string {
	return "plugin:" + strings.TrimSpace(pluginID) + ":" + strings.TrimSpace(field)
}

// RegistryAccount returns the canonical keychain account key for a private registry token.
func RegistryAccount(registryID string) string {
	return "registry:" + strings.TrimSpace(registryID)
}

// Resolve resolves a stored KeyRef under service into its plaintext secret:
//   - "" -> "", nil
//   - "$ENV_VAR" or "${ENV_VAR}" -> os.Getenv(ENV_VAR)
//   - "keychain:<account>" -> OS keychain lookup under service
//   - any other literal -> returned as-is (in-memory/test override)
func Resolve(service, ref string) (string, error) {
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
		if strings.TrimSpace(service) == "" {
			service = ServicePlugins
		}
		return currentBackend().Load(service, account)
	}
	return ref, nil
}

// Save stores secret in the OS keychain under (service, account) and returns the
// safe "keychain:<account>" reference token suitable for settings.json.
func Save(service, account, secret string) (string, error) {
	account = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(account), "keychain:"))
	secret = strings.TrimSpace(secret)
	if account == "" {
		return "", errors.New("account is required")
	}
	if secret == "" {
		return "", errors.New("secret is empty")
	}
	if strings.TrimSpace(service) == "" {
		service = ServicePlugins
	}
	if err := currentBackend().Save(service, account, secret); err != nil {
		return "", err
	}
	return KeychainRef(account), nil
}

// Delete removes a stored credential from the OS keychain.
func Delete(service, account string) error {
	account = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(account), "keychain:"))
	if account == "" {
		return nil
	}
	if strings.TrimSpace(service) == "" {
		service = ServicePlugins
	}
	return currentBackend().Delete(service, account)
}

// Has reports whether ref currently resolves to a non-empty secret.
func Has(service, ref string) bool {
	if strings.TrimSpace(ref) == "" {
		return false
	}
	v, err := Resolve(service, ref)
	return err == nil && strings.TrimSpace(v) != ""
}
