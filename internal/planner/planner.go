// Package planner diffs the desired page tree against the state file and
// produces the list of actions push will execute: create/update/move per
// page plus prune candidates for state entries whose source is gone.
package planner

import (
	"sort"

	"github.com/ehles/svod/internal/mapping"
	"github.com/ehles/svod/internal/render"
	"github.com/ehles/svod/internal/state"
)

// ActionKind is what push needs to do with a page.
type ActionKind string

const (
	Create ActionKind = "create"
	Update ActionKind = "update"
	Move   ActionKind = "move"
	Noop   ActionKind = "ok"
)

// AttachmentOp is one attachment upload needed for a page.
type AttachmentOp struct {
	Name   string
	Source string
	SHA256 string
	Reason string // "new" or "changed"
}

// Action is the planned operation for one page.
type Action struct {
	Kind    ActionKind
	Page    *mapping.Page
	PageID  string // known page id for move/update/noop
	OldRel  string // move: previous relpath in state
	Reason  string
	Storage string
	Hash    string
	SrcHash string
	Labels  []string // desired labels (front-matter)
	Attach  []AttachmentOp
}

// Prune is a state entry whose source file is gone.
type Prune struct {
	Rel       string
	PageState *state.PageState
}

// Plan renders every page (needed for hashes) and diffs against state.
// Pages are returned parents-first. Rename detection: an orphaned state
// entry matched with an untracked page by source hash (strict), or by
// title when unambiguous, becomes a Move that keeps the page id.
// Remaining orphans are returned as prune candidates; push only acts on
// them with --prune / --prune-delete.
func Plan(root *mapping.Page, rendered map[string]render.Result, st *state.State) ([]*Action, []*Prune) {
	treeKeys := map[string]bool{}
	var actions []*Action
	for _, p := range root.Flat() {
		treeKeys[p.RelPath] = true
		res := rendered[p.RelPath]
		var labels []string
		if p.Doc != nil {
			labels = p.Doc.Meta.Labels
		}
		hash := render.Hash(p.Title, res.Storage, labels)
		srcHash := ""
		if p.SourceFile != "" && p.Doc != nil {
			srcHash = render.SourceHash(p.Doc.Body)
		}
		a := &Action{
			Page:    p,
			Storage: res.Storage,
			Hash:    hash,
			SrcHash: srcHash,
			Labels:  labels,
		}
		ps, tracked := st.Pages[p.RelPath]
		switch {
		case !tracked:
			a.Kind = Create
			a.Reason = "new page"
		case ps.Hash != hash:
			a.Kind = Update
			a.Reason = reasonForDiff(ps, p)
			a.PageID = ps.PageID
		default:
			a.Kind = Noop
			a.PageID = ps.PageID
		}
		a.Attach = attachmentOps(res, ps)
		actions = append(actions, a)
	}

	// orphan rels, deterministic order
	orphanRels := make([]string, 0, len(st.Pages))
	for rel := range st.Pages {
		if !treeKeys[rel] {
			orphanRels = append(orphanRels, rel)
		}
	}
	sort.Strings(orphanRels)

	orphanRels = detectMoves(actions, st, orphanRels)

	prunes := make([]*Prune, 0, len(orphanRels))
	for _, rel := range orphanRels {
		if ps, ok := st.Pages[rel]; ok {
			prunes = append(prunes, &Prune{Rel: rel, PageState: ps})
		}
	}
	return actions, prunes
}

// detectMoves pairs orphaned state entries with untracked pages:
// first pass by equal source hash, second by equal title when exactly
// one orphan and one untracked candidate share it. Matched actions
// become moves. Returns the orphan rels that found no match.
func detectMoves(actions []*Action, st *state.State, orphanRels []string) []string {
	untracked := map[int]bool{} // indexes into actions
	for i, a := range actions {
		if a.Kind == Create {
			untracked[i] = true
		}
	}

	match := func(pick func(a *Action) bool) (int, bool) {
		found := -1
		for i := range untracked {
			if pick(actions[i]) {
				if found >= 0 {
					return -1, false // ambiguous
				}
				found = i
			}
		}
		return found, found >= 0
	}

	take := func(orphanRel string, idx int) {
		ps := st.Pages[orphanRel]
		a := actions[idx]
		a.Kind = Move
		a.PageID = ps.PageID
		a.OldRel = orphanRel
		a.Reason = "renamed from " + orphanRel
		delete(untracked, idx)
		for j, rel := range orphanRels {
			if rel == orphanRel {
				orphanRels = append(orphanRels[:j], orphanRels[j+1:]...)
				break
			}
		}
	}

	// pass 1: same source hash (rename without edits)
	for _, rel := range append([]string(nil), orphanRels...) {
		ps := st.Pages[rel]
		if ps.SrcHash == "" {
			continue
		}
		if idx, ok := match(func(a *Action) bool { return a.SrcHash == ps.SrcHash }); ok {
			take(rel, idx)
		}
	}

	// pass 2: same resolved title, only when unambiguous
	for _, rel := range append([]string(nil), orphanRels...) {
		ps := st.Pages[rel]
		if ps.Title == "" {
			continue
		}
		claimants := 0
		for _, other := range orphanRels {
			if st.Pages[other].Title == ps.Title {
				claimants++
			}
		}
		if claimants != 1 {
			continue
		}
		if idx, ok := match(func(a *Action) bool { return a.Page.Title == ps.Title }); ok {
			take(rel, idx)
		}
	}
	return orphanRels
}

func reasonForDiff(ps *state.PageState, p *mapping.Page) string {
	if ps.Title != p.Title {
		return "title changed"
	}
	var labels []string
	if p.Doc != nil {
		labels = p.Doc.Meta.Labels
	}
	if !equalStrings(ps.Labels, labels) {
		return "labels changed"
	}
	return "content changed"
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	set := map[string]bool{}
	for _, s := range a {
		set[s] = true
	}
	for _, s := range b {
		if !set[s] {
			return false
		}
	}
	return true
}

// attachmentOps diffs needed attachments against the tracked ones.
func attachmentOps(res render.Result, ps *state.PageState) []AttachmentOp {
	var ops []AttachmentOp
	tracked := map[string]string{}
	if ps != nil {
		for n, sha := range ps.Attachments {
			tracked[n] = sha
		}
	}
	for _, att := range res.Attachments {
		sha, exists := tracked[att.Name]
		if exists && sha == att.SHA256 {
			continue
		}
		reason := "new"
		if exists {
			reason = "changed"
		}
		ops = append(ops, AttachmentOp{Name: att.Name, Source: att.Source, SHA256: att.SHA256, Reason: reason})
	}
	return ops
}
