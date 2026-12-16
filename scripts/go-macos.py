"""Run Go with Gode's macOS focus and scroll fixes in a temporary MyGo copy."""
import json
import os
from pathlib import Path
import shutil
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


def patch_mygo(path, version, edits):
    source = path.read_text(encoding="utf-8")
    if version != "v0.11.1" or any(source.count(old) != 1 for old, _ in edits):
        sys.exit(f"MyGo {version} {path.name} changed. Review the macOS frame scheduling workaround.")
    for old, new in edits:
        source = source.replace(old, new)
    path.write_text(source, encoding="utf-8")


def patch_scroll_link(path, version):
    # A 60 Hz scroll on a 120 Hz display routinely has an empty tick.
    # Keep an already running link for that gap without requesting a frame.
    # Recheck both the input and idle paths before upgrading the pinned MyGo.
    edits = (
        ("\tlinkRunning bool\n", "\tlinkRunning bool\n\tscrollUntil time.Time\n"),
        (
            "\treturn s.w.h.SurfaceEvent(ev)\n",
            "\ttaken := s.w.h.SurfaceEvent(ev)\n"
            "\tif taken && ev.Kind == platform.PointerScroll && ev.Precise && (ev.DX != 0 || ev.DY != 0) && s.linkRunning {\n"
            "\t\ts.scrollUntil = time.Now().Add(30 * time.Millisecond)\n"
            "\t}\n"
            "\treturn taken\n",
        ),
        (
            "\t\t\tif s == nil || !s.due && !s.deferred {\n",
            "\t\t\tif s == nil || !s.due && !s.deferred {\n"
            "\t\t\t\tif s != nil && time.Now().Before(s.scrollUntil) {\n"
            "\t\t\t\t\treturn\n"
            "\t\t\t\t}\n",
        ),
    )
    patch_mygo(path, version, edits)


def patch_metal_resume(path, version):
    # An idle trim shrinks the spare textures, leaving the displayed layer
    # and its window geometry intact. Only that restore can keep presenting
    # asynchronously. Still drain the 1x1 drawable and invalidate all damage.
    edits = (
        (
            "\tchanged := r.setLayerWide(r.wide)\n",
            "\tchanged := r.setLayerWide(r.wide)\n"
            "\trestore := r.trimmed && !r.occluded && !r.synced && !changed &&\n"
            "\t\ts.Width == r.w && s.Height == r.h && scale == r.scale &&\n"
            "\t\tmsgRect(r.superlayer, sel(\"bounds\")) == r.bounds\n",
        ),
        (
            "\tsync := changed || holes || r.holes\n",
            "\tsync := changed && !restore || holes || r.holes\n",
        ),
        (
            "\tif sync {\n\t\t// A drawable fetched before",
            "\tif sync || restore {\n\t\t// A drawable fetched before",
        ),
    )
    patch_mygo(path, version, edits)


def main(args):
    os.chdir(ROOT)
    if sys.platform != "darwin":
        return subprocess.call(["go", *args])
    module = json.loads(subprocess.check_output(["go", "mod", "download", "-json", MYGO]))
    window = Path("internal/darwin/window.go")
    source = (Path(module["Dir"]) / window).read_text(encoding="utf-8")
    # Drop this workaround once the pinned MyGo attaches the view first.
    if ATTACH + FOCUS not in source and source.count(FOCUS + ATTACH) != 1:
        sys.exit("MyGo window initialization changed. Review the macOS focus workaround.")

    # Never edit the shared module cache or the project's module files.
    with tempfile.TemporaryDirectory(prefix="gode-macos-") as tmp:
        with zipfile.ZipFile(module["Zip"]) as archive:
            archive.extractall(tmp)
        local = Path(tmp) / "mygo"
        (Path(tmp) / (MYGO + "@" + module["Version"])).rename(local)
        (local / window).write_text(source.replace(FOCUS + ATTACH, ATTACH + FOCUS), encoding="utf-8")
        darwin = local / "internal/darwin"
        metal = local / "internal/gpu/metal"
        patch_scroll_link(darwin / "surface.go", module["Version"])
        patch_metal_resume(metal / "metal.go", module["Version"])
        if args and args[0] == "test":
            tests = ROOT / "scripts/testdata/mygo"
            shutil.copyfile(tests / "scroll_link_test.go", darwin / "gode_scroll_link_test.go")
            shutil.copyfile(tests / "metal_resume_test.go", metal / "gode_metal_resume_test.go")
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
