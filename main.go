// Gode is an AI-native pure-Go IDE built on MyGo.
package main

import (
	_ "embed"
	"encoding/json"

	"gode/internal/buildinfo"
	"gode/internal/cli"
)

//go:embed mygo.json
var embeddedManifest []byte

//go:embed CHANGELOG.md
var embeddedChangelog string

func main() {
	var m struct {
		Version string `json:"version"`
	}
	if json.Unmarshal(embeddedManifest, &m) == nil && m.Version != "" {
		buildinfo.SetAppVersion(m.Version)
	}
	buildinfo.SetChangelog(embeddedChangelog)
	cli.Run()
}
