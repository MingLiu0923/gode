package plugins

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"sync"

	gp "gode/pkg/godeplugin"
)

// Preferences are UTF-8 strings in a bounded file per plugin/workspace.
// No paths, credentials, document snapshots or executable settings are
// interpreted by this storage service.
const storageQuota = 64 << 10

var preferencesMu sync.Mutex

type preference struct {
	Found bool   `json:"found"`
	Value string `json:"value,omitempty"`
}

func (s *EditorSession) storage(e gp.Effect) (preference, error) {
	var result preference
	if !s.allowed(gp.CapabilityStorage, gp.PermissionStorage) || s.workspace.storageID == "" || e.Capability() != gp.CapabilityStorage ||
		e.Validate() != nil {
		return result, os.ErrPermission
	}
	preferencesMu.Lock()
	defer preferencesMu.Unlock()
	if !s.allowed(gp.CapabilityStorage, gp.PermissionStorage) {
		return result, os.ErrPermission
	}
	dir := s.manager.UserPluginsDir()
	if dev := s.owner.development; dev != nil {
		dir = dev.home
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return result, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return result, err
	}
	defer root.Close()
	if err = root.Mkdir(".storage", 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return result, err
	}
	st, err := root.Lstat(".storage")
	if err != nil || !st.IsDir() {
		return result, os.ErrPermission
	}
	folder, err := root.OpenRoot(".storage")
	if err != nil {
		return result, err
	}
	defer folder.Close()
	name := s.workspace.storageID + ".json"
	values := map[string]string{}
	st, err = folder.Lstat(name)
	if err == nil {
		if !st.Mode().IsRegular() || st.Size() > storageQuota {
			return result, os.ErrPermission
		}
		f, err := folder.Open(name)
		if err != nil {
			return result, err
		}
		data, err := io.ReadAll(io.LimitReader(f, storageQuota+1))
		f.Close()
		if err != nil || len(data) > storageQuota || json.Unmarshal(data, &values) != nil || values == nil {
			return result, errors.New("invalid plugin preferences")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return result, err
	}
	switch e.Type {
	case "storage.get":
		result.Value, result.Found = values[e.Key]
		return result, nil
	case "storage.set":
		values[e.Key] = e.Value
		result.Found = true
	case "storage.delete":
		delete(values, e.Key)
	default:
		return result, os.ErrPermission
	}
	data, err := json.Marshal(values)
	if err != nil || len(data) > storageQuota || len(values) > 256 {
		return result, errors.New("plugin preference quota exceeded")
	}
	tmp := randomHex(16) + ".tmp"
	f, err := folder.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return result, err
	}
	defer folder.Remove(tmp)
	_, err = f.Write(data)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return result, err
	}
	if !s.allowed(gp.CapabilityStorage, gp.PermissionStorage) {
		return result, os.ErrPermission
	}
	return result, folder.Rename(tmp, name)
}
