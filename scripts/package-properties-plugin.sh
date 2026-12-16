#!/usr/bin/env bash
set -euo pipefail

usage() {
  cat <<'USAGE'
Usage: scripts/package-properties-plugin.sh [--sample] OUTPUT.zip

Build the standalone Properties plugin for GOOS/GOARCH (default host).
Pass --sample to copy app.properties beside the zip if it does not exist.
Requires Bash and the Go toolchain. Prints the archive's SHA-256 digest.

  scripts/package-properties-plugin.sh --sample /tmp/gode/properties.zip
  GOOS=windows GOARCH=amd64 scripts/package-properties-plugin.sh /tmp/gode/properties-windows-amd64.zip
USAGE
}

sample=false
case "${1:-}" in
  --help|-h) usage; exit 0 ;;
  --sample) sample=true; shift ;;
esac
if [[ $# != 1 || $1 != *.zip ]]; then
  usage >&2
  exit 2
fi

root="$(cd "$(dirname "$0")/.." && pwd)"
mkdir -p "$(dirname "$1")"
dest="$(cd "$(dirname "$1")" && pwd)"
archive="$dest/$(basename "$1")"
stage="$(mktemp -d "$dest/.properties.XXXXXXXX")"
trap 'rm -f "$stage/archive.go" "$stage/properties.exe" "$stage/plugin.zip"; rmdir "$stage"' EXIT

cd "$root"
export CGO_ENABLED=0
go build -buildvcs=false -trimpath -o "$stage/properties.exe" ./examples/plugins/properties/cmd

# Use Go's standard library on the build host so cross-builds also get
# portable ZIP paths, stable timestamps and explicit Unix executable bits.
cat >"$stage/archive.go" <<'GO'
package main

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"time"
)

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

func main() {
	manifest, err := os.ReadFile("examples/plugins/properties/gode-plugin.json")
	check(err)
	var plugin struct {
		Runtime struct{ Entry map[string]string }
	}
	check(json.Unmarshal(manifest, &plugin))
	entry := plugin.Runtime.Entry["any"]
	if entry != "bin/properties.exe" {
		log.Fatal("unexpected Properties plugin entry")
	}
	binary, err := os.ReadFile(os.Args[1])
	check(err)
	out, err := os.Create(os.Args[2])
	check(err)
	sum := sha256.New()
	w := zip.NewWriter(io.MultiWriter(out, sum))
	add := func(name string, mode os.FileMode, data []byte) {
		h := zip.FileHeader{Name: name, Method: zip.Deflate, Modified: time.Date(1980, 1, 1, 0, 0, 0, 0, time.UTC)}
		h.SetMode(mode)
		f, err := w.CreateHeader(&h)
		check(err)
		_, err = f.Write(data)
		check(err)
	}
	add("gode-plugin.json", 0644, manifest)
	add(entry, 0755, binary)
	check(w.Close())
	check(out.Close())
	check(os.Rename(os.Args[2], os.Args[3]))
	fmt.Printf("%x  %s\n", sum.Sum(nil), os.Args[3])
}
GO

GOOS="$(go env GOHOSTOS)" GOARCH="$(go env GOHOSTARCH)" \
  go run -buildvcs=false "$stage/archive.go" "$stage/properties.exe" "$stage/plugin.zip" "$archive"
if [[ $sample == true && ! -e "$dest/app.properties" && ! -L "$dest/app.properties" ]]; then
  cp examples/plugins/properties/app.properties "$dest/app.properties"
fi
