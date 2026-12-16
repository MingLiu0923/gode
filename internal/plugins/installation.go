package plugins

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"time"
	"weak"
)

// Managers have per-window grants and overlays. An installer changes the
// shared on-disk packages, so interested windows must all rescan on commit.
var installationWindows sync.Map // weak.Pointer[Manager] -> struct{}

func refreshInstallations(dir string) {
	target, err := os.Stat(dir)
	if err != nil {
		return
	}
	var managers []*Manager
	installationWindows.Range(func(k, _ any) bool {
		m := k.(weak.Pointer[Manager]).Value()
		if m == nil || m.closed.Load() {
			installationWindows.Delete(k)
			return true
		}
		if info, err := os.Stat(m.userDir); err == nil && os.SameFile(target, info) {
			managers = append(managers, m)
		}
		return true
	})
	// Do not call back into a window while holding a filesystem lock.
	for _, m := range managers {
		m.Reload()
	}
}

const catalogLockName = ".installation.lock"

var ErrInstallationChanged = errors.New("插件安装记录已变化，请重新检查版本和权限")

func (im InstalledManifest) record(id string) InstalledRecord {
	for _, r := range im.Plugins {
		if r.ID == id {
			return r
		}
	}
	return InstalledRecord{}
}

// Lock files live outside replaceable package directories. Keep their inode
// stable for other processes. Directory transactions wait for the previous
// writer. Package changes always fail fast when a document is open.
func installationLock(ctx context.Context, dir, name string, exclusive, create bool) (func(), error) {
	flags := os.O_RDONLY
	if create {
		flags = os.O_RDWR | os.O_CREATE
	}
	f, err := os.OpenFile(filepath.Join(dir, name), flags, 0600)
	if !create && errors.Is(err, os.ErrNotExist) {
		return func() {}, nil
	}
	if err != nil {
		return nil, err
	}
	release := sync.OnceFunc(func() { _ = f.Close() })
	for {
		if err := ctx.Err(); err != nil {
			release()
			return nil, err
		}
		ok, err := tryInstallationLock(f, exclusive)
		if err != nil {
			release()
			return nil, err
		}
		if ok {
			return release, nil
		}
		if name != catalogLockName {
			release()
			return nil, ErrEditorInUse
		}
		select {
		case <-ctx.Done():
			release()
			return nil, ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// Hold this shared lease while starting an installed executable and for the
// lifetime of every installed editor. Do not take it for a private dev copy.
func (m *Manager) pinInstallation(p *catalogPlugin) (func(), error) {
	if p.source != SourceInstalled || p.record.ID == "" {
		return func() {}, nil
	}
	release, err := installationLock(context.Background(), m.userDir, ".package-"+p.manifest.ID+".lock", false, true)
	if err != nil {
		return nil, err
	}
	if !m.installationCurrent(p) {
		release()
		return nil, errInstanceRetired
	}
	return release, nil
}

func (m *Manager) installationCurrent(p *catalogPlugin) bool {
	if p.source != SourceInstalled {
		return true
	}
	if !reflect.DeepEqual(p.record, loadInstalledRecords(m.userDir)[p.manifest.ID]) {
		if !p.instance.retired.Swap(true) {
			go m.Reload()
		}
		return false
	}
	return true
}

// Lock order is catalog, local package, cross-process package, manager.
// Download, extraction, consent and archive verification happen beforehand.
func (ins *Installer) beginChange(ctx context.Context, id string, expected *InstalledRecord) (InstalledManifest, func(), error) {
	var empty InstalledManifest
	if err := os.MkdirAll(ins.baseDir, 0755); err != nil {
		return empty, nil, err
	}
	unlock, err := installationLock(ctx, ins.baseDir, catalogLockName, true, true)
	if err != nil {
		return empty, nil, err
	}
	manifest, err := readInstalledManifest(ins.baseDir)
	if err != nil {
		unlock()
		return empty, nil, err
	}
	if expected != nil && !reflect.DeepEqual(*expected, manifest.record(id)) {
		unlock()
		return empty, nil, ErrInstallationChanged
	}
	local, err := reserveEditorPackage(ins.baseDir, id, true)
	if err != nil {
		unlock()
		return empty, nil, err
	}
	cross, err := installationLock(ctx, ins.baseDir, ".package-"+id+".lock", true, true)
	if err != nil {
		local()
		unlock()
		return empty, nil, err
	}
	release := func() { cross(); local(); unlock() }
	if ins.mgr != nil {
		end, err := ins.mgr.beginSwap(id)
		if err != nil {
			release()
			return empty, nil, err
		}
		return manifest, func() { end(); release(); refreshInstallations(ins.baseDir) }, nil
	}
	return manifest, func() { release(); refreshInstallations(ins.baseDir) }, nil
}
