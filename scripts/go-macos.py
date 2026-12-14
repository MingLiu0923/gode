"""Run Go with MyGo's AppKit content view attached before assigning focus."""
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import zipfile


ROOT = Path(__file__).resolve().parents[1]
MYGO = "github.com/egoist/mygo"
ATTACH = '\tsend(w.win, "setContentView:", uintptr(w.view))\n'
FOCUS = (
    '\tif w.surface != nil {\n'
    '\t\tsend(w.win, "makeFirstResponder:", uintptr(w.surface.view))\n'
    '\t}\n'
)


def main(args):
    os.chdir(ROOT)
    if sys.platform != "darwin":
        return subprocess.call(["go", *args])
    module = json.loads(subprocess.check_output(["go", "mod", "download", "-json", MYGO]))
    window = Path("internal/darwin/window.go")
    source = (Path(module["Dir"]) / window).read_text(encoding="utf-8")
    # Drop this workaround once the pinned MyGo attaches the view first.
    if ATTACH + FOCUS in source:
        return subprocess.call(["go", *args])
    if source.count(FOCUS + ATTACH) != 1:
        sys.exit("MyGo window initialization changed. Review the macOS focus workaround.")

    # Never edit the shared module cache or the project's module files.
    with tempfile.TemporaryDirectory(prefix="gode-macos-") as tmp:
        with zipfile.ZipFile(module["Zip"]) as archive:
            archive.extractall(tmp)
        local = Path(tmp) / "mygo"
        (Path(tmp) / (MYGO + "@" + module["Version"])).rename(local)
        (local / window).write_text(source.replace(FOCUS + ATTACH, ATTACH + FOCUS), encoding="utf-8")
        work = Path(tmp) / "go.work"
        version = subprocess.check_output(["go", "list", "-m", "-f", "{{.GoVersion}}"], text=True)
        work.write_text("go " + version, encoding="utf-8")
        subprocess.run(
            ["go", "work", "edit", f"-use={ROOT}", f"-replace={MYGO}=./mygo", str(work)],
            check=True,
        )
        # Gode and its tests launch Go tools in other projects. Only the
        # compiler should see the temporary workspace.
        if args and args[0] in ("run", "test"):
            args = [args[0], "-exec=/usr/bin/env -u GOWORK", *args[1:]]
        return subprocess.call(["go", *args], env=dict(os.environ, GOWORK=str(work)))


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
