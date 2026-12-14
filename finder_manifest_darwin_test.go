package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"testing"
)

func TestVoicePermissionsInMacApp(t *testing.T) {
	raw, err := os.ReadFile("mygo.json")
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		MacOS struct{ InfoPlist map[string]any }
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"NSMicrophoneUsageDescription", "NSSpeechRecognitionUsageDescription"} {
		if value, _ := manifest.MacOS.InfoPlist[key].(string); value == "" {
			t.Errorf("missing %s", key)
		}
	}
}

// MyGo replaces the whole CFBundleDocumentTypes key. Keep the macOS override
// in sync when a portable file association is added or renamed.
func TestFinderDocumentTypesMatchManifest(t *testing.T) {
	out, err := exec.Command("python3", "scripts/sync-macos-document-types.py", "--check").CombinedOutput()
	if err != nil {
		t.Fatalf("check Finder document types: %v\n%s", err, out)
	}
}
