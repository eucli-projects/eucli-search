package dispatch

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

// CursorEntry stores one O(1) in-place round-robin cursor position.
type CursorEntry struct {
	NextIndex int       `json:"nextIndex"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// CursorSnapshot is the sorted public view of one persisted round-robin cursor.
type CursorSnapshot struct {
	Scope     string    `json:"scope"`
	NextIndex int       `json:"nextIndex"`
	UpdatedAt time.Time `json:"updatedAt"`
}

type cursorStateFile struct {
	SchemaVersion int                    `json:"schemaVersion"`
	Cursors       map[string]CursorEntry `json:"cursors"`
}

// CursorStore persists O(1) bounded round-robin cursors across invocations with file locking and atomic writes.
type CursorStore struct {
	dir datadir.Resolved
	now func() time.Time
}

// NewCursorStore constructs a cursor store backed by system UTC time.
func NewCursorStore(dir datadir.Resolved) *CursorStore {
	return NewCursorStoreWithClock(dir, func() time.Time { return time.Now().UTC() })
}

// NewCursorStoreWithClock constructs a cursor store with an injectable clock for deterministic tests.
func NewCursorStoreWithClock(dir datadir.Resolved, clock func() time.Time) *CursorStore {
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &CursorStore{dir: dir, now: clock}
}

// NextOffset returns the current rotation offset in [0, count) and atomically advances the cursor in place.
func (s *CursorStore) NextOffset(scope string, count int) (int, error) {
	if count <= 1 {
		return 0, nil
	}
	key := strings.ToLower(strings.TrimSpace(scope))
	if key == "" {
		return 0, nil
	}
	var offset int
	err := s.dir.WithWriteLock(func() error {
		st, err := s.load()
		if err != nil {
			return err
		}
		cur := st.Cursors[key]
		offset = cur.NextIndex % count
		if offset < 0 {
			offset += count
		}
		st.Cursors[key] = CursorEntry{
			NextIndex: (offset + 1) % count,
			UpdatedAt: s.now().UTC(),
		}
		return s.saveLocked(st)
	})
	return offset, err
}

// List returns all persisted cursors sorted deterministically by scope name.
func (s *CursorStore) List() ([]CursorSnapshot, error) {
	st, err := s.load()
	if err != nil {
		return nil, err
	}
	out := make([]CursorSnapshot, 0, len(st.Cursors))
	for k, entry := range st.Cursors {
		out = append(out, CursorSnapshot{
			Scope:     k,
			NextIndex: entry.NextIndex,
			UpdatedAt: entry.UpdatedAt,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Scope < out[j].Scope })
	return out, nil
}

// Delete removes one cursor scope if present (used when deleting a named preset).
func (s *CursorStore) Delete(scope string) (bool, error) {
	key := strings.ToLower(strings.TrimSpace(scope))
	if key == "" {
		return false, nil
	}
	removed := false
	err := s.dir.WithWriteLock(func() error {
		st, err := s.load()
		if err != nil {
			return err
		}
		if _, ok := st.Cursors[key]; !ok {
			return nil
		}
		delete(st.Cursors, key)
		removed = true
		return s.saveLocked(st)
	})
	return removed, err
}

// Clear removes matching cursor scopes (exact match, preset:<name>, or all when target is empty).
func (s *CursorStore) Clear(target string) (int, error) {
	clean := strings.ToLower(strings.TrimSpace(target))
	removed := 0
	err := s.dir.WithWriteLock(func() error {
		st, err := s.load()
		if err != nil {
			return err
		}
		for k := range st.Cursors {
			if clean == "" || k == clean || k == "preset:"+clean {
				delete(st.Cursors, k)
				removed++
			}
		}
		if removed == 0 {
			return nil
		}
		return s.saveLocked(st)
	})
	return removed, err
}

func (s *CursorStore) load() (cursorStateFile, error) {
	raw, err := os.ReadFile(s.dir.DispatchStatePath())
	if err != nil {
		if os.IsNotExist(err) {
			return cursorStateFile{SchemaVersion: 1, Cursors: map[string]CursorEntry{}}, nil
		}
		return cursorStateFile{}, exitcode.ConfigErr("DISPATCH_STATE_READ_FAILED", fmt.Sprintf("读取轮询游标状态失败: %v", err), err)
	}
	var st cursorStateFile
	if err := json.Unmarshal(raw, &st); err != nil {
		return cursorStateFile{}, exitcode.ConfigErr("DISPATCH_STATE_CORRUPT", fmt.Sprintf("轮询游标状态文件损坏: %v", err), err)
	}
	if st.Cursors == nil {
		st.Cursors = map[string]CursorEntry{}
	}
	return st, nil
}

func (s *CursorStore) saveLocked(st cursorStateFile) error {
	st.SchemaVersion = 1
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return exitcode.InternalErr("序列化轮询游标状态失败", err)
	}
	raw = append(raw, '\n')
	return s.dir.AtomicWrite(identity.DispatchStateFileName, raw, 0o644)
}
