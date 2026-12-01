// Package state persists the mapping between source files and Confluence
// pages in svod.state.json (committed next to the docs).
package state

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// PageState is the tracked state of one published page.
type PageState struct {
	PageID      string            `json:"pageId"`
	Title       string            `json:"title"`
	ParentID    string            `json:"parentId,omitempty"`
	Hash        string            `json:"hash"`                  // render hash incl. renderer version
	SrcHash     string            `json:"srcHash"`               // source md hash, for rename detection
	Attachments map[string]string `json:"attachments,omitempty"` // name -> sha256
	Labels      []string          `json:"labels,omitempty"`

	// OrphanRel is set by the planner for entries whose source is gone;
	// not serialized.
	OrphanRel string `json:"-"`
}

// State is the whole tracked tree, keyed by source relpath ("/"-separated).
type State struct {
	Version int                   `json:"version"`
	Pages   map[string]*PageState `json:"pages"`
}

// New returns an empty state with the current schema version.
func New() *State {
	return &State{Version: 1, Pages: map[string]*PageState{}}
}

// Load reads the state file; a missing file yields a fresh state.
func Load(path string) (*State, error) {
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return New(), nil
	}
	if err != nil {
		return nil, fmt.Errorf("read state: %w", err)
	}
	st := New()
	if err := json.Unmarshal(raw, st); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if st.Pages == nil {
		st.Pages = map[string]*PageState{}
	}
	return st, nil
}

// Save writes the state atomically (tmp file + rename).
func (s *State) Save(path string) error {
	raw, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".svod-state-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op after successful rename
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	return nil
}
