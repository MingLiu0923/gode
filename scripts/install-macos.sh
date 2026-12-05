#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
"$ROOT_DIR/scripts/package-macos.sh"

# Install Gode.app into /Applications (falling back to ~/Applications if permission denied)
TARGET_APPS="/Applications"
if [ ! -w "$TARGET_APPS" ]; then
  TARGET_APPS="$HOME/Applications"
  mkdir -p "$TARGET_APPS"
fi

rm -rf "$TARGET_APPS/Gode.app"
cp -R "$ROOT_DIR/dist/Gode.app" "$TARGET_APPS/Gode.app"
echo "Installed $TARGET_APPS/Gode.app"

# Link `gode` CLI into ~/.local/bin (and /usr/local/bin if writable)
mkdir -p "$HOME/.local/bin"
ln -sf "$TARGET_APPS/Gode.app/Contents/MacOS/Gode" "$HOME/.local/bin/gode"
echo "Linked CLI -> $HOME/.local/bin/gode"
if [ -d "/usr/local/bin" ] && [ -w "/usr/local/bin" ]; then
  ln -sf "$TARGET_APPS/Gode.app/Contents/MacOS/Gode" "/usr/local/bin/gode"
  echo "Linked CLI -> /usr/local/bin/gode"
fi
