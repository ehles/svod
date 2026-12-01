package pusher_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/ehles/svod/internal/client"
	"github.com/ehles/svod/internal/mapping"
	"github.com/ehles/svod/internal/planner"
	"github.com/ehles/svod/internal/pusher"
	"github.com/ehles/svod/internal/render"
	"github.com/ehles/svod/internal/state"
)

type fakeConf struct {
	calls     []string
	nextID    int
	byTitle   map[string][]client.Page // FindByTitle results
	labels    map[string][]string      // PageLabels state
	archiveEr error
}

func (f *fakeConf) CreatePage(ctx context.Context, space, parentID, title, storage, message string) (*client.Page, error) {
	f.nextID++
	f.calls = append(f.calls, "create:"+title+"@"+parentID)
	return &client.Page{ID: itoa(f.nextID), Title: title}, nil
}

func (f *fakeConf) UpdatePage(ctx context.Context, pageID, space, parentID, title, storage, message string) (*client.Page, error) {
	what := "update"
	if parentID != "" {
		what = "move"
	}
	f.calls = append(f.calls, what+":"+pageID+"→"+parentID)
	return &client.Page{ID: pageID, Title: title}, nil
}

func (f *fakeConf) FindByTitle(ctx context.Context, space, title string) ([]client.Page, error) {
	f.calls = append(f.calls, "find:"+title)
	return f.byTitle[title], nil
}

func (f *fakeConf) UploadAttachment(ctx context.Context, pageID, name string, content []byte) error {
	f.calls = append(f.calls, "attach:"+name+"@"+pageID)
	return nil
}

func (f *fakeConf) TrashPage(ctx context.Context, pageID string) error {
	f.calls = append(f.calls, "trash:"+pageID)
	return nil
}

func (f *fakeConf) PurgePage(ctx context.Context, pageID string) error {
	f.calls = append(f.calls, "purge:"+pageID)
	return nil
}

func (f *fakeConf) ArchivePages(ctx context.Context, ids []string) error {
	if f.archiveEr != nil {
		return f.archiveEr
	}
	for _, id := range ids {
		f.calls = append(f.calls, "archive:"+id)
	}
	return nil
}

func itoa(n int) string {
	return string(rune('0' + n))
}

func page(rel, title string, parent *mapping.Page) *mapping.Page {
	p := &mapping.Page{RelPath: rel, Title: title, Parent: parent}
	if parent != nil {
		parent.Children = append(parent.Children, p)
	}
	return p
}

func act(kind planner.ActionKind, p *mapping.Page) *planner.Action {
	return &planner.Action{Kind: kind, Page: p, Storage: "<p/>", Hash: "h", SrcHash: "s"}
}

func runPush(t *testing.T, cl pusher.Confluence, actions []*planner.Action, prunes []*planner.Prune, opts pusher.Options) (*pusher.Stats, *state.State) {
	t.Helper()
	st := state.New()
	statePath := filepath.Join(t.TempDir(), "state.json")
	for _, a := range actions {
		if a.Kind == planner.Update || a.Kind == planner.Move || a.Kind == planner.Noop {
			st.Pages[a.Page.RelPath] = &state.PageState{PageID: a.PageID, Title: a.Page.Title, Hash: "old", SrcHash: "s"}
		}
	}
	for _, p := range prunes {
		st.Pages[p.Rel] = p.PageState
	}
	stats, err := pusher.Push(context.Background(), cl, "DOC", "100", actions, prunes, st, statePath, "msg", opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	return stats, st
}

func TestMoveTransfersStateKey(t *testing.T) {
	root := page(".", "Root", nil)
	moved := page("new-name.md", "New Name", root)
	a := act(planner.Move, moved)
	a.PageID = "7"
	a.OldRel = "old-name.md"

	_, st := runPush(t, &fakeConf{}, []*planner.Action{act(planner.Noop, root), a}, nil, pusher.Options{})

	if _, old := st.Pages["old-name.md"]; old {
		t.Error("old state key must be dropped after a move")
	}
	ps := st.Pages["new-name.md"]
	if ps == nil || ps.PageID != "7" || ps.Title != "New Name" {
		t.Errorf("new state entry: %+v", ps)
	}
}

func TestAdoptUniqueMatch(t *testing.T) {
	root := page(".", "Root", nil)
	_ = act(planner.Noop, root)
	fresh := page("guide.md", "Guide", root)

	fake := &fakeConf{byTitle: map[string][]client.Page{
		"Guide": {{ID: "55", Title: "Guide", Ancestors: []client.Ancestor{{ID: "1"}}}},
	}}
	// root page id in push is "100" but parent pageIDs map has "." -> need noop root to register id;
	// fake parent for guide is "." -> after noop root with PageID "1"? simpler: root noop PageID "1"
	actions := []*planner.Action{{Kind: planner.Noop, Page: root, PageID: "1", Storage: "x", Hash: "h"}, act(planner.Create, fresh)}
	stats, st := runPush(t, fake, actions, nil, pusher.Options{Adopt: true})

	if stats.Adopted != 1 || stats.Created != 0 {
		t.Errorf("stats: %+v", stats)
	}
	found := false
	for _, c := range fake.calls {
		if c == "find:Guide" {
			found = true
		}
	}
	if !found {
		t.Errorf("adopt must search by title, calls: %v", fake.calls)
	}
	if ps := st.Pages["guide.md"]; ps == nil || ps.PageID != "55" {
		t.Errorf("state must keep adopted page id: %+v", st.Pages["guide.md"])
	}
}

func TestPruneArchiveFallbackToTrash(t *testing.T) {
	fake := &fakeConf{archiveEr: errors.New("404")}
	prunes := []*planner.Prune{
		{Rel: "guide", PageState: &state.PageState{PageID: "9"}},
		{Rel: "guide/a.md", PageState: &state.PageState{PageID: "8"}},
	}
	_, st := runPush(t, fake, nil, prunes, pusher.Options{PruneMode: pusher.PruneArchive})

	if len(st.Pages) != 0 {
		t.Errorf("pruned entries must leave state: %v", st.Pages)
	}
	trashed := 0
	for _, c := range fake.calls {
		if len(c) > 6 && c[:6] == "trash:" {
			trashed++
		}
	}
	if trashed != 2 {
		t.Errorf("archive failure must trash every page, calls: %v", fake.calls)
	}
	if fake.calls[0] != "trash:8" {
		t.Errorf("children must be trashed before parents: %v", fake.calls)
	}
}

func TestPruneDeletePurges(t *testing.T) {
	fake := &fakeConf{}
	prunes := []*planner.Prune{{Rel: "x.md", PageState: &state.PageState{PageID: "3"}}}
	_, st := runPush(t, fake, nil, prunes, pusher.Options{PruneMode: pusher.PruneDelete})

	if len(st.Pages) != 0 {
		t.Errorf("state not cleaned: %v", st.Pages)
	}
	want := []string{"trash:3", "purge:3"}
	if len(fake.calls) != 2 || fake.calls[0] != want[0] || fake.calls[1] != want[1] {
		t.Errorf("calls: %v, want %v", fake.calls, want)
	}
}

func TestPushCreatesParentsFirst(t *testing.T) {
	root := page(".", "Root", nil)
	child := page("guide", "Guide", root)
	_ = page("guide/a.md", "A", child)

	fake := &fakeConf{}
	actions := []*planner.Action{act(planner.Create, root), act(planner.Create, child), act(planner.Create, child.Children[0])}
	_, st := runPush(t, fake, actions, nil, pusher.Options{})

	if fake.calls[0] != "create:Root@100" {
		t.Errorf("root under configured parent: %v", fake.calls)
	}
	if fake.calls[1] != "create:Guide@1" {
		t.Errorf("child under root page id: %v", fake.calls)
	}
	if st.Pages["."].PageID != "1" || st.Pages["guide"].ParentID != "1" {
		t.Errorf("state parents: %+v", st.Pages)
	}
}

var _ = render.Hash // keep import parity if unused later

func (f *fakeConf) PageLabels(ctx context.Context, pageID string) ([]string, error) {
	return f.labels[pageID], nil
}

func (f *fakeConf) AddLabels(ctx context.Context, pageID string, names []string) error {
	f.labels[pageID] = append(f.labels[pageID], names...)
	for _, n := range names {
		f.calls = append(f.calls, "label+:"+n)
	}
	return nil
}

func (f *fakeConf) DeleteLabel(ctx context.Context, pageID, name string) error {
	f.calls = append(f.calls, "label-:"+name)
	return nil
}

func TestLabelsSynced(t *testing.T) {
	root := page(".", "Root", nil)
	child := page("a.md", "A", root)
	a := act(planner.Create, child)
	a.Labels = []string{"docs", "core"}

	fake := &fakeConf{labels: map[string][]string{}}
	stats, st := runPush(t, fake, []*planner.Action{act(planner.Noop, root), a}, nil, pusher.Options{})

	if ps := st.Pages["a.md"]; ps == nil || len(ps.Labels) != 2 {
		t.Errorf("state labels: %+v", st.Pages["a.md"])
	}
	added := 0
	for _, c := range fake.calls {
		if len(c) > 7 && c[:7] == "label+:" {
			added++
		}
	}
	if added != 2 {
		t.Errorf("expected 2 label adds, calls: %v", fake.calls)
	}
	_ = stats
}
