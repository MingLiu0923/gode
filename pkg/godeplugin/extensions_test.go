package godeplugin

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

func TestExtensionWireRoundTrip(t *testing.T) {
	for _, name := range []string{"spreadsheet", "canvas", "properties"} {
		t.Run(name, func(t *testing.T) {
			data, err := os.ReadFile("../../docs/plugin-extension/" + name + ".json")
			if err != nil {
				t.Fatal(err)
			}
			checkWireRoundTrip(t, data, &Manifest{})
		})
	}
	checkWireRoundTrip(t, []byte(`{"keybindings":[{"key":"Cmd+K","target":"main","command":"open"}]}`), &ContributesSpec{})
	checkWireRoundTrip(t, []byte(`{"protocolVersion":1,"godeVersion":"dev","locale":"en","hostCapabilities":["surface/1"]}`), &InitParams{})
	checkWireRoundTrip(t, []byte(`{"name":"test","version":"1","protocolVersion":1,"capabilities":["surface/1"]}`), &InitResult{})
}

func TestLegacyWireKeepsOptionalFieldsAbsent(t *testing.T) {
	checkWireRoundTrip(t, []byte(`{"sidebarViews":[{"id":"view","title":"Inbox"}]}`), &ContributesSpec{})
	checkWireRoundTrip(t, []byte(`{"protocolVersion":1,"godeVersion":"dev","locale":"zh-Hans"}`), &InitParams{})
	checkWireRoundTrip(t, []byte(`{"name":"test","version":"1","protocolVersion":1}`), &InitResult{})
}

func TestNegotiateCapabilitiesMatchesOnlyExactValidVersions(t *testing.T) {
	host := []string{"ui.native/1", "editor/1", "editor/1", "ui.grid/1", "bad", "", "x/0", "X/2", "example.custom/3"}
	peer := []string{"ui.grid/2", "example.custom/3", "editor/1", "ui.native/1", "bad", "", "x/0", "X/2"}
	got := NegotiateCapabilities(host, peer)
	if !reflect.DeepEqual(got, []string{"editor/1", "example.custom/3", "ui.native/1"}) {
		t.Fatalf("negotiated %v", got)
	}
	got[0] = "changed"
	if host[0] != "ui.native/1" || peer[0] != "ui.grid/2" || len(NegotiateCapabilities(nil, peer)) != 0 || len(NegotiateCapabilities(host, nil)) != 0 {
		t.Fatal("mutated input or granted capabilities in a v1 handshake")
	}
}

func checkWireRoundTrip(t *testing.T, original []byte, dst any) {
	t.Helper()
	if err := json.Unmarshal(original, dst); err != nil {
		t.Fatal(err)
	}
	reencoded, err := json.Marshal(dst)
	if err != nil {
		t.Fatal(err)
	}
	var want, got any
	if err := json.Unmarshal(original, &want); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(reencoded, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(want, got) {
		t.Errorf("wire fields changed: %s -> %s", original, reencoded)
	}
}
