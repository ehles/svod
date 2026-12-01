package state_test

import (
	"path/filepath"
	"testing"

	"github.com/ehles/svod/internal/state"
)

func TestRoundtrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "svod.state.json")
	st := state.New()
	st.Pages["docs/guide"] = &state.PageState{
		PageID:      "123",
		Title:       "Guide",
		ParentID:    "100",
		Hash:        "aa",
		SrcHash:     "bb",
		Attachments: map[string]string{"img.png": "cc"},
	}
	if err := st.Save(path); err != nil {
		t.Fatal(err)
	}
	got, err := state.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	ps := got.Pages["docs/guide"]
	if ps == nil || ps.PageID != "123" || ps.Title != "Guide" || ps.Attachments["img.png"] != "cc" {
		t.Errorf("roundtrip mismatch: %+v", ps)
	}
}

func TestLoadMissing(t *testing.T) {
	st, err := state.Load(filepath.Join(t.TempDir(), "nope.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Pages) != 0 {
		t.Error("missing file should give empty state")
	}
}
