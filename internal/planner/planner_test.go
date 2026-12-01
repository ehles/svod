package planner_test

import (
	"testing"

	"github.com/ehles/svod/internal/mapping"
	"github.com/ehles/svod/internal/parse"
	"github.com/ehles/svod/internal/planner"
	"github.com/ehles/svod/internal/render"
	"github.com/ehles/svod/internal/state"
)

func testPage(rel, title string, children ...*mapping.Page) *mapping.Page {
	p := &mapping.Page{RelPath: rel, Title: title}
	for _, c := range children {
		c.Parent = p
		p.Children = append(p.Children, c)
	}
	return p
}

func renderAll(root *mapping.Page) map[string]render.Result {
	out := map[string]render.Result{}
	for _, p := range root.Flat() {
		out[p.RelPath] = render.Result{Storage: "<p>" + p.Title + "</p>"}
	}
	return out
}

func kinds(actions []*planner.Action) map[string]planner.ActionKind {
	m := map[string]planner.ActionKind{}
	for _, a := range actions {
		m[a.Page.RelPath] = a.Kind
	}
	return m
}

func TestDiffKinds(t *testing.T) {
	root := testPage(".", "Root",
		testPage("guide", "Guide", testPage("guide/a.md", "A")),
		testPage("new.md", "New"),
	)
	rendered := renderAll(root)
	st := state.New()
	st.Pages["."] = &state.PageState{PageID: "1", Hash: render.Hash("Root", rendered["."].Storage, nil)}
	st.Pages["guide"] = &state.PageState{PageID: "2", Hash: render.Hash("Guide", rendered["guide"].Storage, nil)}
	st.Pages["guide/a.md"] = &state.PageState{PageID: "3", Hash: "stale"}
	st.Pages["gone.md"] = &state.PageState{PageID: "9"}

	actions, prunes := planner.Plan(root, rendered, st)
	k := kinds(actions)
	if k["."] != planner.Noop || k["guide"] != planner.Noop {
		t.Errorf("unchanged pages: %+v", k)
	}
	if k["guide/a.md"] != planner.Update {
		t.Errorf("guide/a.md: %v", k["guide/a.md"])
	}
	if k["new.md"] != planner.Create {
		t.Errorf("new.md: %v", k["new.md"])
	}
	if len(prunes) != 1 || prunes[0].Rel != "gone.md" || prunes[0].PageState.PageID != "9" {
		t.Errorf("prunes: %+v", prunes)
	}
}

func TestParentFirstOrder(t *testing.T) {
	root := testPage(".", "Root", testPage("a", "A", testPage("a/b.md", "B")))
	actions, _ := planner.Plan(root, map[string]render.Result{}, state.New())
	want := []string{".", "a", "a/b.md"}
	if len(actions) != len(want) {
		t.Fatalf("got %d actions", len(actions))
	}
	for i, a := range actions {
		if a.Page.RelPath != want[i] {
			t.Errorf("action %d is %s, want %s", i, a.Page.RelPath, want[i])
		}
	}
}

func TestRenameDetectedBySrcHash(t *testing.T) {
	doc, err := parse.Parse([]byte("# Same\n\nbody"))
	if err != nil {
		t.Fatal(err)
	}
	root := testPage(".", "Root", testPage("renamed.md", "Renamed"))
	root.Children[0].SourceFile = "renamed.md"
	root.Children[0].Doc = doc
	rendered := renderAll(root)

	st := state.New()
	st.Pages["."] = &state.PageState{PageID: "1", Hash: render.Hash("Root", rendered["."].Storage, nil)}
	st.Pages["old-name.md"] = &state.PageState{
		PageID:  "7",
		Title:   "Old Name",
		Hash:    "whatever",
		SrcHash: render.SourceHash(doc.Body),
	}

	actions, prunes := planner.Plan(root, rendered, st)
	if len(prunes) != 0 {
		t.Fatalf("rename should not leave prunes: %+v", prunes)
	}
	var move *planner.Action
	for _, a := range actions {
		if a.Page.RelPath == "renamed.md" {
			move = a
		}
	}
	if move == nil || move.Kind != planner.Move {
		t.Fatalf("renamed.md kind = %v, want move", kinds(actions)["renamed.md"])
	}
	if move.PageID != "7" || move.OldRel != "old-name.md" {
		t.Errorf("move lost origin: pageID=%q oldRel=%q", move.PageID, move.OldRel)
	}
}

func TestRenameByTitleFallback(t *testing.T) {
	root := testPage(".", "Root", testPage("new-place.md", "Stable Title"))
	rendered := renderAll(root)

	st := state.New()
	st.Pages["."] = &state.PageState{PageID: "1", Hash: render.Hash("Root", rendered["."].Storage, nil)}
	st.Pages["old-place.md"] = &state.PageState{PageID: "8", Title: "Stable Title", Hash: "h", SrcHash: "aaa"}

	actions, prunes := planner.Plan(root, rendered, st)
	if len(prunes) != 0 {
		t.Fatalf("expected title fallback match, prunes: %+v", prunes)
	}
	if k := kinds(actions)["new-place.md"]; k != planner.Move {
		t.Errorf("new-place.md kind = %v, want move (title fallback)", k)
	}
}

func TestAmbiguousTitleNoMove(t *testing.T) {
	root := testPage(".", "Root",
		testPage("one.md", "Overview"),
		testPage("two.md", "Overview"),
	)
	rendered := renderAll(root)
	st := state.New()
	st.Pages["."] = &state.PageState{PageID: "1", Hash: render.Hash("Root", rendered["."].Storage, nil)}
	st.Pages["old.md"] = &state.PageState{PageID: "9", Title: "Overview", Hash: "h", SrcHash: "x"}

	_, prunes := planner.Plan(root, rendered, st)
	if len(prunes) != 1 || prunes[0].Rel != "old.md" {
		t.Errorf("ambiguous title must not become a move; prunes: %+v", prunes)
	}
}

func TestLabelsChangeTriggersUpdate(t *testing.T) {
	doc, _ := parse.Parse([]byte("---\nlabels: [docs, core]\n---\n# T\n"))
	root := testPage(".", "Root", testPage("a.md", "A"))
	root.Children[0].SourceFile = "a.md"
	root.Children[0].Doc = doc
	rendered := renderAll(root)

	st := state.New()
	st.Pages["."] = &state.PageState{PageID: "1", Hash: render.Hash("Root", rendered["."].Storage, nil)}
	// same render hash, but state labels differ from the front-matter
	st.Pages["a.md"] = &state.PageState{
		PageID: "2", Title: "A",
		Hash:   render.Hash("A", rendered["a.md"].Storage, []string{"docs"}),
		Labels: []string{"docs"},
	}

	actions, _ := planner.Plan(root, rendered, st)
	for _, a := range actions {
		if a.Page.RelPath == "a.md" {
			if a.Kind != planner.Update || a.Reason != "labels changed" {
				t.Errorf("a.md: kind=%v reason=%q, want update/labels changed", a.Kind, a.Reason)
			}
		}
	}
}
