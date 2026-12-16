#!/usr/bin/env bash
# Local immutable reference for plugin-only format and UI upgrades. Does not tag,
# publish, install, or replace an existing app or a prior snapshot.
set -euo pipefail

root="$(cd "$(dirname "$0")/.." && pwd -P)"
usage() {
  echo "Usage: scripts/freeze-grid-host.sh [--stage-e | --stage-f] [--verify] [OUTPUT_DIRECTORY]"
}
mode=build
stage=C
folder=plugin-platform-v2-c
while (( $# )); do
  case "$1" in
    --help|-h) usage; exit 0 ;;
    --verify) mode=verify ;;
    --stage-e|--stage-f)
      if [[ "$stage" != C ]]; then usage >&2; exit 2; fi
      if [[ "$1" == --stage-e ]]; then
        stage=E; folder=plugin-platform-v2-e
      else
        stage=F; folder=plugin-platform-v2-f
      fi ;;
    -*) usage >&2; exit 2 ;;
    *) break ;;
  esac
  shift
done
if (( $# > 1 )); then usage >&2; exit 2; fi
out="${1:-$root/dist/$folder}"

if [[ "$mode" == build ]]; then
  # mkdir without -p on the leaf makes a second invocation fail safely.
  mkdir -p "$(dirname "$out")"
  if ! mkdir "$out"; then
    echo "Choose a new directory or use --verify to check the frozen host." >&2
    exit 1
  fi
  out="$(cd "$out" && pwd -P)"
  cd "$root"
  export CGO_ENABLED=0
  export GOFLAGS="${GOFLAGS:-} -trimpath -buildvcs=false"
  if [[ "$(go env GOHOSTOS)" == darwin ]]; then
    GODE_MACOS_APP_DIR="$out/Gode.app" ./scripts/package-macos.sh
    codesign --verify --deep --strict "$out/Gode.app"
  fi
  GOOS=linux GOARCH=amd64 go build -ldflags="-s -w" -o "$out/gode-linux-amd64" .
  GOOS=windows GOARCH=amd64 go build -ldflags="-s -w" -o "$out/gode-windows-amd64.exe" .
  {
    echo "Gode Plugin Platform v2 / $stage"
    echo "Working tree base $(git rev-parse HEAD)"
    echo "Toolchain $(go version)"
    echo "Capabilities surface/1 editor/1 ui.native/1 ui.grid/1"
    if [[ "$stage" == E || "$stage" == F ]]; then
      echo "Extensions panel/1 menus/1 keybindings/1 events/1 workspace.list/1 workspace.pick/1 storage/1"
      echo "ui.webview/1 on verified macOS only. Native fallback on other platforms."
    fi
    if [[ "$stage" == F ]]; then
      echo "Optional runtime provider inventory: surface.providers/1"
      echo "Development tools: plugin validate, plugin test, plugin dev --watch --debug"
      echo "Local user processes without OS sandbox. Window-local development trust and rollback."
    fi
    echo "Local verification build. Match the exact binaries using SHA256SUMS."
  } > "$out/BUILD.txt"
fi

python3 - "$mode" "$out" "$stage" <<'PY'
from hashlib import sha256
from pathlib import Path
import sys

mode, out, stage = sys.argv[1], Path(sys.argv[2]), sys.argv[3]
if (out / "BUILD.txt").read_text().splitlines()[0] != f"Gode Plugin Platform v2 / {stage}":
    sys.exit("Host stage does not match the requested baseline")
manifest = out / "SHA256SUMS"
def digest(path):
    h = sha256()
    with path.open("rb") as f:
        for chunk in iter(lambda: f.read(1 << 20), b""):
            h.update(chunk)
    return h.hexdigest()

if mode == "build":
    files = sorted(p for p in out.rglob("*") if p.is_file())
    with manifest.open("x", encoding="utf-8", newline="\n") as f:
        for p in files:
            f.write(f"{digest(p)}  {p.relative_to(out).as_posix()}\n")

entries = manifest.read_text(encoding="utf-8").splitlines()
if not entries:
    sys.exit("Empty host manifest")
if stage == "F":
    expected_names = [line.split("  ", 1)[1] for line in entries]
    actual_names = sorted(p.relative_to(out).as_posix() for p in out.rglob("*")
                          if p != manifest and (p.is_file() or p.is_symlink()))
    if expected_names != actual_names:
        sys.exit("Host inventory does not match the frozen snapshot")
for line in entries:
    expected, name = line.split("  ", 1)
    path = out / name
    if not path.resolve().is_relative_to(out.resolve()) or path.is_symlink() or digest(path) != expected:
        sys.exit(f"Host verification failed: {name}")
    print(f"OK {name}")
print(f"SHA256SUMS {digest(manifest)}")
PY
