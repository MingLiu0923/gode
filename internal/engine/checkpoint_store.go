package engine

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui/editor"
)

const (
	checkpointStoreVersion = 1

	defaultMaxPersistedCheckpoints = 40
	defaultMaxSnapshotFileBytes    = 512 * 1024      // 512 KiB per individual file snapshot
	defaultMaxCheckpointStoreBytes = 8 * 1024 * 1024 // 8 MiB unique uncompressed blobs (~1-2 MiB gzipped)
	defaultMaxCheckpointAge        = 14 * 24 * time.Hour
	defaultCheckpointDebounce      = 300 * time.Millisecond
)

// CheckpointStoreLimits configures the size, count, and retention bounds used
// when persisting AI review baselines and turn checkpoints to disk. Zero fields
// fall back to safe production defaults.
type CheckpointStoreLimits struct {
	MaxCheckpoints int
	MaxFileBytes   int
	MaxTotalBytes  int
	MaxAge         time.Duration
	Debounce       time.Duration
}

func (l CheckpointStoreLimits) normalized() CheckpointStoreLimits {
	if l.MaxCheckpoints <= 0 {
		l.MaxCheckpoints = defaultMaxPersistedCheckpoints
	}
	if l.MaxFileBytes <= 0 {
		l.MaxFileBytes = defaultMaxSnapshotFileBytes
	}
	if l.MaxTotalBytes <= 0 {
		l.MaxTotalBytes = defaultMaxCheckpointStoreBytes
	}
	if l.MaxAge <= 0 {
		l.MaxAge = defaultMaxCheckpointAge
	}
	if l.Debounce <= 0 {
		l.Debounce = defaultCheckpointDebounce
	}
	return l
}

type persistedFileSnapshot struct {
	// Baselines store the current owners. A checkpoint stores the owners
	// that would remain pending if that turn were rolled back.
	ReviewSessions []string  `json:"review_sessions,omitempty"`
	AbsPath        string    `json:"abs_path"`
	RelPath        string    `json:"rel_path,omitempty"`
	ExistedOnDisk  bool      `json:"existed_on_disk,omitempty"`
	HadOpenBuffer  bool      `json:"had_open_buffer,omitempty"`
	WasModified    bool      `json:"was_modified,omitempty"`
	HasDiskBefore  bool      `json:"has_disk_before,omitempty"`
	PreBlob        string    `json:"pre_blob,omitempty"`
	DiskBlob       string    `json:"disk_blob,omitempty"`
	SavedHash      string    `json:"saved_hash,omitempty"`
	CapturedAt     time.Time `json:"captured_at"`
}

type persistedCheckpoint struct {
	ID        string                            `json:"id"`
	SessionID string                            `json:"session_id,omitempty"`
	Label     string                            `json:"label,omitempty"`
	CreatedAt time.Time                         `json:"created_at"`
	Task      bool                              `json:"task,omitempty"`
	Files     map[string]*persistedFileSnapshot `json:"files"`
}

type persistedCheckpointState struct {
	Version     int                               `json:"version"`
	SavedAt     time.Time                         `json:"saved_at"`
	AIEdited    []string                          `json:"ai_edited,omitempty"`
	AIBaselines map[string]*persistedFileSnapshot `json:"ai_baselines,omitempty"`
	Checkpoints []persistedCheckpoint             `json:"checkpoints,omitempty"`
	Blobs       map[string]string                 `json:"blobs,omitempty"`
}

// SetCheckpointStorePath enables bounded, gzip-compressed persistence of AI
// edited review baselines and Pre-Turn Checkpoints at path.
func (e *Engine) SetCheckpointStorePath(path string) {
	e.cpStoreMu.Lock()
	e.cpStorePath = strings.TrimSpace(path)
	e.cpStoreMu.Unlock()
}

// SetCheckpointStoreLimits overrides retention/size limits (primarily for tests).
func (e *Engine) SetCheckpointStoreLimits(limits CheckpointStoreLimits) {
	e.cpStoreMu.Lock()
	e.cpStoreLimits = limits
	e.cpStoreMu.Unlock()
}

func (e *Engine) checkpointStoreConfig() (string, CheckpointStoreLimits) {
	e.cpStoreMu.Lock()
	defer e.cpStoreMu.Unlock()
	return e.cpStorePath, e.cpStoreLimits.normalized()
}

func (e *Engine) scheduleCheckpointSave() {
	e.cpStoreMu.Lock()
	if e.cpStorePath == "" || e.cpStoreClosed {
		e.cpStoreMu.Unlock()
		return
	}
	e.cpDirty = true
	delay := e.cpStoreLimits.normalized().Debounce
	if e.cpSaveTimer != nil {
		e.cpSaveTimer.Reset(delay)
		e.cpStoreMu.Unlock()
		return
	}
	e.cpSaveTimer = time.AfterFunc(delay, func() {
		e.flushCheckpointFromTimer()
	})
	e.cpStoreMu.Unlock()
}

func (e *Engine) flushCheckpointFromTimer() {
	e.cpSaveMu.Lock()
	defer e.cpSaveMu.Unlock()

	e.cpStoreMu.Lock()
	if e.cpStoreClosed || !e.cpDirty || e.cpStorePath == "" {
		e.cpStoreMu.Unlock()
		return
	}
	path := e.cpStorePath
	limits := e.cpStoreLimits.normalized()
	e.cpSaveTimer = nil
	e.cpDirty = false
	e.cpStoreMu.Unlock()

	_ = e.saveCheckpointStateLocked(path, limits, time.Now())
}

// FlushCheckpointState cancels any pending debounce timer and synchronously
// persists the current bounded AI review & checkpoint state to disk.
func (e *Engine) FlushCheckpointState() error {
	e.cpSaveMu.Lock()
	defer e.cpSaveMu.Unlock()

	e.cpStoreMu.Lock()
	path := e.cpStorePath
	limits := e.cpStoreLimits.normalized()
	if e.cpSaveTimer != nil {
		e.cpSaveTimer.Stop()
		e.cpSaveTimer = nil
	}
	e.cpDirty = false
	e.cpStoreMu.Unlock()

	if path == "" {
		return nil
	}
	return e.saveCheckpointStateLocked(path, limits, time.Now())
}

func (e *Engine) closeCheckpointStore() {
	e.cpSaveMu.Lock()
	defer e.cpSaveMu.Unlock()

	e.cpStoreMu.Lock()
	e.cpStoreClosed = true
	path := e.cpStorePath
	limits := e.cpStoreLimits.normalized()
	dirty := e.cpDirty
	if e.cpSaveTimer != nil {
		e.cpSaveTimer.Stop()
		e.cpSaveTimer = nil
	}
	e.cpDirty = false
	e.cpStoreMu.Unlock()

	if path != "" && dirty {
		_ = e.saveCheckpointStateLocked(path, limits, time.Now())
	}
}

func (e *Engine) saveCheckpointStateLocked(path string, limits CheckpointStoreLimits, now time.Time) error {
	state := e.buildPersistedCheckpointState(limits, now)
	if len(state.AIEdited) == 0 && len(state.AIBaselines) == 0 && len(state.Checkpoints) == 0 {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}

	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	var gzBuf bytes.Buffer
	gw, err := gzip.NewWriterLevel(&gzBuf, gzip.BestSpeed)
	if err != nil {
		return err
	}
	if _, err := gw.Write(raw); err != nil {
		_ = gw.Close()
		return err
	}
	if err := gw.Close(); err != nil {
		return err
	}
	return writeCheckpointFileAtomic(path, gzBuf.Bytes())
}

func writeCheckpointFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".ai-cp-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

func blobHashKey(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

func snapshotDiskText(snap *FileSnapshot) string {
	if snap == nil || snap.diskBefore == nil {
		return ""
	}
	var sb strings.Builder
	if _, err := snap.diskBefore.WriteTo(&sb); err != nil {
		return ""
	}
	return sb.String()
}

func (e *Engine) buildPersistedCheckpointState(limits CheckpointStoreLimits, now time.Time) persistedCheckpointState {
	limits = limits.normalized()

	// Snapshot references under read lock, copying immutable values cleanly.
	e.mu.RLock()
	editedPaths := make([]string, 0, len(e.aiEdited))
	for p, state := range e.aiEdited {
		if state != nil {
			editedPaths = append(editedPaths, filepath.Clean(p))
		}
	}
	sort.Strings(editedPaths)

	baselines := make(map[string]FileSnapshot, len(editedPaths))
	for _, p := range editedPaths {
		if snap := e.aiBaselines[p]; snap != nil {
			baseline := *snap
			baseline.priorSessions = e.aiEdited[p].sessions
			baselines[p] = baseline
		}
	}

	type cpCopy struct {
		id        string
		sessionID string
		label     string
		createdAt time.Time
		task      bool
		files     map[string]FileSnapshot
	}
	cps := make([]cpCopy, 0, len(e.checkpoints))
	for _, cp := range e.checkpoints {
		if cp == nil || len(cp.Files) == 0 {
			continue
		}
		files := make(map[string]FileSnapshot, len(cp.Files))
		for k, v := range cp.Files {
			if v != nil {
				files[filepath.Clean(k)] = *v
			}
		}
		if len(files) == 0 {
			continue
		}
		cps = append(cps, cpCopy{
			id:        cp.ID,
			sessionID: cp.SessionID,
			label:     cp.Label,
			createdAt: cp.CreatedAt,
			task:      cp.task,
			files:     files,
		})
	}
	e.mu.RUnlock()

	blobs := make(map[string]string)
	usedBytes := 0
	cutoff := now.Add(-limits.MaxAge)

	encodeSnap := func(snap FileSnapshot, staged map[string]string) (*persistedFileSnapshot, int, bool) {
		addContent := func(text string) (string, int, bool) {
			if text == "" {
				return "", 0, true
			}
			if len(text) > limits.MaxFileBytes || strings.IndexByte(text, 0) >= 0 {
				return "", 0, false
			}
			key := blobHashKey(text)
			if _, exists := blobs[key]; exists {
				return key, 0, true
			}
			if _, exists := staged[key]; exists {
				return key, 0, true
			}
			staged[key] = text
			return key, len(text), true
		}

		preKey, preDelta, ok := addContent(snap.PreContent)
		if !ok {
			return nil, 0, false
		}
		hasDiskBefore := snap.diskBefore != nil
		diskKey := ""
		diskDelta := 0
		if hasDiskBefore {
			diskText := snapshotDiskText(&snap)
			if diskText == snap.PreContent {
				diskKey = preKey
			} else if diskText != "" {
				var okDisk bool
				diskKey, diskDelta, okDisk = addContent(diskText)
				if !okDisk {
					return nil, 0, false
				}
			}
		}
		savedHex := ""
		if snap.savedHash != nil {
			savedHex = hex.EncodeToString(snap.savedHash[:])
		}
		return &persistedFileSnapshot{
			ReviewSessions: snap.priorSessions,
			AbsPath:        filepath.Clean(snap.AbsPath),
			RelPath:        snap.RelPath,
			ExistedOnDisk:  snap.ExistedOnDisk,
			HadOpenBuffer:  snap.HadOpenBuffer,
			WasModified:    snap.WasModified,
			HasDiskBefore:  hasDiskBefore,
			PreBlob:        preKey,
			DiskBlob:       diskKey,
			SavedHash:      savedHex,
			CapturedAt:     snap.CapturedAt,
		}, preDelta + diskDelta, true
	}

	out := persistedCheckpointState{
		Version:     checkpointStoreVersion,
		SavedAt:     now,
		AIBaselines: make(map[string]*persistedFileSnapshot),
	}

	// Priority 1: Active pending AI review baselines so "N files to review"
	// survives restarts ahead of older checkpoint history.
	for _, p := range editedPaths {
		snap, hasSnap := baselines[p]
		if !hasSnap {
			continue
		}
		staged := make(map[string]string)
		ps, delta, ok := encodeSnap(snap, staged)
		if !ok || usedBytes+delta > limits.MaxTotalBytes {
			continue
		}
		for k, v := range staged {
			blobs[k] = v
		}
		usedBytes += delta
		out.AIEdited = append(out.AIEdited, p)
		out.AIBaselines[p] = ps
	}

	// Priority 2: Non-empty turn checkpoints newest-to-oldest within count, age,
	// and total uncompressed blob byte budgets.
	var keptRev []persistedCheckpoint
	for i := len(cps) - 1; i >= 0 && len(keptRev) < limits.MaxCheckpoints; i-- {
		cp := cps[i]
		if !cp.createdAt.IsZero() && cp.createdAt.Before(cutoff) {
			continue
		}
		fileKeys := make([]string, 0, len(cp.files))
		for k := range cp.files {
			fileKeys = append(fileKeys, k)
		}
		sort.Strings(fileKeys)

		staged := make(map[string]string)
		pFiles := make(map[string]*persistedFileSnapshot, len(fileKeys))
		delta := 0
		for _, fk := range fileKeys {
			ps, d, ok := encodeSnap(cp.files[fk], staged)
			if !ok {
				continue
			}
			pFiles[fk] = ps
			delta += d
		}
		if len(pFiles) == 0 {
			continue
		}
		if usedBytes+delta > limits.MaxTotalBytes {
			// Budget exhausted; skip this older checkpoint (newer ones are kept).
			continue
		}
		for k, v := range staged {
			blobs[k] = v
		}
		usedBytes += delta
		keptRev = append(keptRev, persistedCheckpoint{
			ID:        cp.id,
			SessionID: cp.sessionID,
			Label:     cp.label,
			CreatedAt: cp.createdAt,
			Task:      cp.task,
			Files:     pFiles,
		})
	}

	if len(keptRev) > 0 {
		slices.Reverse(keptRev)
		out.Checkpoints = keptRev
	}
	if len(blobs) > 0 {
		out.Blobs = blobs
	}
	if len(out.AIBaselines) == 0 {
		out.AIBaselines = nil
	}
	return out
}

// LoadCheckpointState loads persisted AI review baselines and Pre-Turn Checkpoints
// from the configured store path, reconciling each pending review file against
// the current open buffer (including Hot Exit restored edits) or disk file so
// already-reverted files never show up as stale ghost reviews.
func (e *Engine) LoadCheckpointState() error {
	path, limits := e.checkpointStoreConfig()
	if path == "" {
		return nil
	}
	return e.loadCheckpointStateFrom(path, limits, time.Now())
}

func (e *Engine) loadCheckpointStateFrom(path string, limits CheckpointStoreLimits, now time.Time) error {
	limits = limits.normalized()
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	gr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return err
	}
	defer gr.Close()

	// Hard decompression guard (4x MaxTotalBytes + 2 MiB JSON overhead).
	maxDecoded := int64(limits.MaxTotalBytes)*4 + 2*1024*1024
	decoded, err := io.ReadAll(io.LimitReader(gr, maxDecoded))
	if err != nil {
		return err
	}
	var state persistedCheckpointState
	if err := json.Unmarshal(decoded, &state); err != nil {
		return err
	}
	if state.Version != checkpointStoreVersion {
		return nil
	}

	hydrate := func(ps *persistedFileSnapshot) (*FileSnapshot, bool) {
		if ps == nil || strings.TrimSpace(ps.AbsPath) == "" {
			return nil, false
		}
		clean := filepath.Clean(ps.AbsPath)
		preContent := ""
		if ps.PreBlob != "" {
			v, ok := state.Blobs[ps.PreBlob]
			if !ok {
				return nil, false
			}
			preContent = v
		}
		snap := &FileSnapshot{
			AbsPath:       clean,
			RelPath:       ps.RelPath,
			ExistedOnDisk: ps.ExistedOnDisk,
			HadOpenBuffer: ps.HadOpenBuffer,
			WasModified:   ps.WasModified,
			PreContent:    preContent,
			CapturedAt:    ps.CapturedAt,
			claimPath:     checkpointPath(clean),
		}
		if snap.RelPath == "" {
			snap.RelPath = e.VirtualRelPath(clean)
		}
		if ps.HasDiskBefore || ps.DiskBlob != "" {
			diskText := ""
			diskOK := true
			if ps.DiskBlob != "" {
				diskText, diskOK = state.Blobs[ps.DiskBlob]
			}
			if diskOK {
				tb := editor.NewBuffer(diskText)
				s := tb.Snapshot()
				snap.diskBefore = &s
			}
		}
		if ps.SavedHash != "" {
			if rawHash, err := hex.DecodeString(ps.SavedHash); err == nil && len(rawHash) == sha256.Size {
				var arr [sha256.Size]byte
				copy(arr[:], rawHash)
				snap.savedHash = &arr
			}
		}
		return snap, true
	}

	// Reconcile pending review baselines against current open buffers or disk.
	restoredEdited := make(map[string]*agentReview)
	restoredBaselines := make(map[string]*FileSnapshot)

	e.mu.RLock()
	openDocs := make(map[string]*Document, len(e.docs))
	for k, d := range e.docs {
		openDocs[k] = d
	}
	e.mu.RUnlock()

	for _, rawPath := range state.AIEdited {
		clean := filepath.Clean(rawPath)
		ps := state.AIBaselines[rawPath]
		if ps == nil {
			ps = state.AIBaselines[clean]
		}
		snap, ok := hydrate(ps)
		if !ok {
			continue
		}
		doc := openDocs[clean]
		if !snap.ExistedOnDisk && !snap.HadOpenBuffer {
			// File was created by AI: keep only if it still exists on disk or is open.
			if doc == nil {
				if _, err := os.Stat(clean); err != nil {
					continue
				}
			}
		} else {
			// Existing file: drop stale review if content already equals pre-AI baseline.
			var curText string
			var haveCur bool
			if doc != nil && !doc.Meta().BinaryFile {
				curText = doc.Buffer.String()
				haveCur = true
			} else if diskBytes, err := os.ReadFile(clean); err == nil {
				curText = string(diskBytes)
				haveCur = true
			}
			if haveCur && curText == snap.PreContent {
				continue
			}
		}
		restoredEdited[clean] = &agentReview{sessions: ps.ReviewSessions}
		restoredBaselines[clean] = snap
	}

	cutoff := now.Add(-limits.MaxAge)
	restoredCPs := make([]*TurnCheckpoint, 0, len(state.Checkpoints))
	for _, pcp := range state.Checkpoints {
		if strings.TrimSpace(pcp.ID) == "" || len(pcp.Files) == 0 {
			continue
		}
		if !pcp.CreatedAt.IsZero() && pcp.CreatedAt.Before(cutoff) {
			continue
		}
		files := make(map[string]*FileSnapshot, len(pcp.Files))
		for rawP, pfs := range pcp.Files {
			snap, ok := hydrate(pfs)
			if !ok {
				continue
			}
			clean := filepath.Clean(rawP)
			if base := restoredBaselines[clean]; base != nil && base.CapturedAt.Before(snap.CapturedAt) {
				if len(pfs.ReviewSessions) > 0 || base.PreContent != snap.PreContent {
					snap.priorReview = base
					snap.priorSessions = pfs.ReviewSessions
				}
			}
			files[clean] = snap
		}
		if len(files) == 0 {
			continue
		}
		restoredCPs = append(restoredCPs, &TurnCheckpoint{
			ID:        pcp.ID,
			SessionID: pcp.SessionID,
			Label:     pcp.Label,
			CreatedAt: pcp.CreatedAt,
			Files:     files,
			task:      pcp.Task,
		})
	}

	// Old stores did not record owners. Match a baseline to the original
	// snapshot by capture time, then account for later conversations. Never
	// guess an owner from the active tab or an unrelated historical edit.
	for path, review := range restoredEdited {
		if len(review.sessions) > 0 {
			continue
		}
		var owners *agentReview
		base := restoredBaselines[path]
		for _, cp := range restoredCPs {
			snap := cp.Files[path]
			if snap == nil || snap.CapturedAt.Before(base.CapturedAt) {
				continue
			}
			if owners == nil && (base.CapturedAt.IsZero() || !snap.CapturedAt.Equal(base.CapturedAt)) {
				continue
			}
			if owners != nil && snap.priorReview != nil {
				snap.priorSessions = owners.sessions
			}
			owners = owners.withSession(cp.SessionID)
		}
		if owners == nil {
			owners = owners.withSession("")
		}
		restoredEdited[path] = owners
	}

	e.mu.Lock()
	if e.aiEdited == nil {
		e.aiEdited = make(map[string]*agentReview)
	}
	if e.aiBaselines == nil {
		e.aiBaselines = make(map[string]*FileSnapshot)
	}
	for clean, snap := range restoredBaselines {
		if e.aiEdited[clean] == nil {
			e.aiEdited[clean] = restoredEdited[clean]
		}
		if e.aiBaselines[clean] == nil {
			e.aiBaselines[clean] = snap
		}
		if doc := e.docs[clean]; doc != nil {
			doc.agentDiff = nil
		}
	}
	existingIDs := make(map[string]bool, len(e.checkpoints))
	for _, cp := range e.checkpoints {
		existingIDs[cp.ID] = true
	}
	var mergedCPs []*TurnCheckpoint
	for _, cp := range restoredCPs {
		if !existingIDs[cp.ID] {
			mergedCPs = append(mergedCPs, cp)
		}
	}
	mergedCPs = append(mergedCPs, e.checkpoints...)
	e.checkpoints = mergedCPs
	e.trimCheckpointsLocked()
	e.mu.Unlock()

	if len(restoredEdited) > 0 || len(restoredCPs) > 0 {
		e.notifyChange()
	}
	return nil
}
