package secrets

import (
	"errors"
	"sync"
	"testing"
)

type memBackend struct {
	mu   sync.Mutex
	data map[string]string
}

func (m *memBackend) key(service, account string) string { return service + "\x00" + account }

func (m *memBackend) Save(service, account, secret string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.data == nil {
		m.data = map[string]string{}
	}
	m.data[m.key(service, account)] = secret
	return nil
}

func (m *memBackend) Load(service, account string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.data[m.key(service, account)]
	if !ok {
		return "", errors.New("not found")
	}
	return v, nil
}

func (m *memBackend) Delete(service, account string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.data, m.key(service, account))
	return nil
}

func TestSecretsResolveAndSave(t *testing.T) {
	restore := SetBackendForTest(&memBackend{})
	defer restore()

	// Empty ref resolves to empty.
	if v, err := Resolve(ServicePlugins, ""); err != nil || v != "" {
		t.Fatalf("empty ref: got (%q, %v)", v, err)
	}

	// Environment variable forms.
	t.Setenv("GODE_TEST_SECRET_TOKEN", "env-secret-123")
	for _, ref := range []string{"$GODE_TEST_SECRET_TOKEN", "${GODE_TEST_SECRET_TOKEN}"} {
		v, err := Resolve(ServicePlugins, ref)
		if err != nil || v != "env-secret-123" {
			t.Fatalf("resolve %q: got (%q, %v)", ref, v, err)
		}
	}
	if _, err := Resolve(ServicePlugins, "$GODE_UNSET_SECRET_TOKEN_XYZ"); err == nil {
		t.Fatal("expected error for unset env var")
	}

	// Keychain round-trip isolated by service namespace.
	acc := PluginAccount("gode.atlassian", "apiToken")
	ref, err := Save(ServicePlugins, acc, "tok-abc")
	if err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	if ref != "keychain:"+acc {
		t.Fatalf("unexpected ref %q", ref)
	}
	if !Has(ServicePlugins, ref) {
		t.Fatal("expected Has=true")
	}
	if Has(ServiceAI, ref) {
		t.Fatal("expected different service namespace to not see plugin secret")
	}
	got, err := Resolve(ServicePlugins, ref)
	if err != nil || got != "tok-abc" {
		t.Fatalf("Resolve keychain: got (%q, %v)", got, err)
	}
	if err := Delete(ServicePlugins, ref); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	if Has(ServicePlugins, ref) {
		t.Fatal("expected Has=false after delete")
	}
}
