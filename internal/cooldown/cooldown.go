package cooldown

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"eucli-search/internal/datadir"
	"eucli-search/internal/exitcode"
	"eucli-search/internal/identity"
)

// LadderWindows defines escalating cooldown durations per consecutive rate-limit/quota strike.
var LadderWindows = []time.Duration{
	15 * time.Minute,
	1 * time.Hour,
	6 * time.Hour,
	24 * time.Hour,
}

// Entry records a single active or historical cooldown bucket.
type Entry struct {
	Key        string    `json:"key"`
	PluginID   string    `json:"pluginId"`
	Keyed      bool      `json:"keyed"`
	Strikes    int       `json:"strikes"`
	Until      time.Time `json:"until"`
	Reason     string    `json:"reason"`
	RecordedAt time.Time `json:"recordedAt"`
}

type stateFile struct {
	SchemaVersion int              `json:"schemaVersion"`
	Entries       map[string]Entry `json:"entries"`
}

// Store persists shared cross-process cooldown buckets with file locking and atomic writes.
type Store struct {
	dir datadir.Resolved
	now func() time.Time
}

// New constructs a cooldown store using system UTC time.
func New(dir datadir.Resolved) *Store {
	return NewWithClock(dir, func() time.Time { return time.Now().UTC() })
}

// NewWithClock constructs a cooldown store with an injectable clock (used by deterministic tests).
func NewWithClock(dir datadir.Resolved, clock func() time.Time) *Store {
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &Store{dir: dir, now: clock}
}

// BucketKey isolates keyed and keyless quota buckets for the same provider plugin.
func BucketKey(pluginID string, keyed bool) string {
	suffix := "keyless"
	if keyed {
		suffix = "keyed"
	}
	return strings.ToLower(strings.TrimSpace(pluginID)) + ":" + suffix
}

// IsCooling reports whether the given provider bucket is currently cooling down.
func (s *Store) IsCooling(pluginID string, keyed bool) (bool, Entry, error) {
	st, err := s.load()
	if err != nil {
		return false, Entry{}, err
	}
	entry, ok := st.Entries[BucketKey(pluginID, keyed)]
	if !ok {
		return false, Entry{}, nil
	}
	if !s.now().Before(entry.Until) {
		return false, Entry{}, nil
	}
	return true, entry, nil
}

// Record increments the strike counter and escalates the cooldown duration for the bucket.
func (s *Store) Record(pluginID string, keyed bool, reason string) (Entry, error) {
	return s.RecordWithHint(pluginID, keyed, reason, 0)
}

// RecordWithHint escalates cooldown duration and honors a larger server Retry-After hint when present.
func (s *Store) RecordWithHint(pluginID string, keyed bool, reason string, retryAfter time.Duration) (Entry, error) {
	var saved Entry
	err := s.dir.WithWriteLock(func() error {
		st, err := s.load()
		if err != nil {
			return err
		}
		now := s.now().UTC()
		key := BucketKey(pluginID, keyed)
		prev := st.Entries[key]
		strikes := prev.Strikes + 1
		idx := strikes - 1
		if idx >= len(LadderWindows) {
			idx = len(LadderWindows) - 1
		}
		window := LadderWindows[idx]
		if retryAfter > window {
			window = retryAfter
		}
		saved = Entry{
			Key:        key,
			PluginID:   strings.ToLower(strings.TrimSpace(pluginID)),
			Keyed:      keyed,
			Strikes:    strikes,
			Until:      now.Add(window),
			Reason:     strings.TrimSpace(reason),
			RecordedAt: now,
		}
		st.Entries[key] = saved
		return s.saveLocked(st)
	})
	return saved, err
}

// List returns all currently active (unexpired) cooldown entries sorted by key.
func (s *Store) List() ([]Entry, error) {
	st, err := s.load()
	if err != nil {
		return nil, err
	}
	now := s.now().UTC()
	out := make([]Entry, 0, len(st.Entries))
	for _, entry := range st.Entries {
		if now.Before(entry.Until) {
			out = append(out, entry)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, nil
}

// Clear removes cooldown entries matching pluginID (or all entries when pluginID is empty).
func (s *Store) Clear(pluginID string) (int, error) {
	target := strings.ToLower(strings.TrimSpace(pluginID))
	removed := 0
	err := s.dir.WithWriteLock(func() error {
		st, err := s.load()
		if err != nil {
			return err
		}
		for k, entry := range st.Entries {
			if target == "" || entry.PluginID == target || k == target {
				delete(st.Entries, k)
				removed++
			}
		}
		return s.saveLocked(st)
	})
	return removed, err
}

func (s *Store) load() (stateFile, error) {
	raw, err := os.ReadFile(s.dir.CooldownsPath())
	if err != nil {
		if os.IsNotExist(err) {
			return stateFile{SchemaVersion: 1, Entries: map[string]Entry{}}, nil
		}
		return stateFile{}, exitcode.ConfigErr("COOLDOWN_READ_FAILED", fmt.Sprintf("读取冷却状态失败: %v", err), err)
	}
	var st stateFile
	if err := json.Unmarshal(raw, &st); err != nil {
		return stateFile{}, exitcode.ConfigErr("COOLDOWN_CORRUPT", fmt.Sprintf("冷却状态文件损坏: %v", err), err)
	}
	if st.Entries == nil {
		st.Entries = map[string]Entry{}
	}
	return st, nil
}

func (s *Store) saveLocked(st stateFile) error {
	st.SchemaVersion = 1
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return exitcode.InternalErr("序列化冷却状态失败", err)
	}
	raw = append(raw, '\n')
	return s.dir.AtomicWrite(identity.CooldownsFileName, raw, 0o644)
}
