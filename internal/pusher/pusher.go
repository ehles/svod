// Package pusher executes planner actions against Confluence: pages
// parents-first (create, update, move, adopt), then attachments, then
// prunes. State is rewritten after every mutation so an interrupted
// push can resume.
package pusher

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/ehles/svod/internal/client"
	"github.com/ehles/svod/internal/planner"
	"github.com/ehles/svod/internal/state"
)

// Confluence is the subset of the REST client push needs; implemented
// by *client.Client, faked in tests.
type Confluence interface {
	CreatePage(ctx context.Context, spaceKey, parentID, title, storage, message string) (*client.Page, error)
	UpdatePage(ctx context.Context, pageID, spaceKey, parentID, title, storage, message string) (*client.Page, error)
	FindByTitle(ctx context.Context, spaceKey, title string) ([]client.Page, error)
	UploadAttachment(ctx context.Context, pageID, name string, content []byte) error
	TrashPage(ctx context.Context, pageID string) error
	PurgePage(ctx context.Context, pageID string) error
	ArchivePages(ctx context.Context, pageIDs []string) error
	PageLabels(ctx context.Context, pageID string) ([]string, error)
	AddLabels(ctx context.Context, pageID string, names []string) error
	DeleteLabel(ctx context.Context, pageID, name string) error
}

// PruneMode controls what happens to state entries without a source.
type PruneMode string

const (
	PruneNone    PruneMode = ""        // warn only
	PruneArchive PruneMode = "archive" // --prune: archive, trash fallback
	PruneDelete  PruneMode = "delete"  // --prune-delete: trash + purge
)

// Options tune one push run.
type Options struct {
	PruneMode PruneMode
	Adopt     bool // --adopt: bind existing pages found by title+parent
}

// Stats summarizes a push.
type Stats struct {
	Created     int
	Updated     int
	Moved       int
	Adopted     int
	Noop        int
	Attachments int
	Labels      int
	Pruned      int
}

// Log receives one line per performed action (nil for silent).
type Log func(format string, args ...any)

// Push executes the planned actions and prunes. statePath is rewritten
// after every mutation for crash resumability.
func Push(ctx context.Context, cl Confluence, space string, rootPage string, actions []*planner.Action, prunes []*planner.Prune, st *state.State, statePath, message string, opts Options, log Log) (*Stats, error) {
	if log == nil {
		log = func(string, ...any) {}
	}
	stats := &Stats{}
	pageIDs := map[string]string{} // relpath -> page id for this run
	for _, a := range actions {
		switch a.Kind {
		case planner.Create:
			stats.Created++
		case planner.Update:
			stats.Updated++
		case planner.Move:
			stats.Moved++
		case planner.Noop:
			stats.Noop++
		}
		pageID, err := ensurePage(ctx, cl, space, rootPage, a, pageIDs, message, opts, log, stats)
		if err != nil {
			return stats, err
		}
		pageIDs[a.Page.RelPath] = pageID

		atts := map[string]string{}
		if prev := st.Pages[a.Page.RelPath]; prev != nil {
			atts = prev.Attachments
			if atts == nil {
				atts = map[string]string{}
			}
		}
		for _, op := range a.Attach {
			content, err := os.ReadFile(op.Source)
			if err != nil {
				return stats, fmt.Errorf("read attachment %s: %w", op.Source, err)
			}
			if err := cl.UploadAttachment(ctx, pageID, op.Name, content); err != nil {
				return stats, err
			}
			atts[op.Name] = op.SHA256
			stats.Attachments++
			log("  attach %s (%s)", op.Name, op.Reason)
		}

		// move: the state key changes; drop the old entry
		if a.Kind == planner.Move && a.OldRel != "" && a.OldRel != a.Page.RelPath {
			delete(st.Pages, a.OldRel)
		}
		ps := st.Pages[a.Page.RelPath]
		if ps == nil {
			ps = &state.PageState{}
			st.Pages[a.Page.RelPath] = ps
		}
		if !labelsEqual(ps.Labels, a.Labels) {
			if err := syncLabels(ctx, cl, pageID, ps.Labels, a.Labels, log); err != nil {
				return stats, err
			}
			stats.Labels += len(a.Labels)
		}
		ps.PageID = pageID
		ps.Title = a.Page.Title
		if parent := a.Page.Parent; parent != nil {
			ps.ParentID = pageIDs[parent.RelPath]
		} else {
			ps.ParentID = rootPage
		}
		ps.Hash = a.Hash
		ps.SrcHash = a.SrcHash
		ps.Attachments = atts
		ps.Labels = a.Labels
		if err := st.Save(statePath); err != nil {
			return stats, fmt.Errorf("save state: %w", err)
		}
	}

	if opts.PruneMode != PruneNone && len(prunes) > 0 {
		if err := prune(ctx, cl, prunes, st, statePath, opts.PruneMode, log, stats); err != nil {
			return stats, err
		}
	}
	return stats, nil
}

// ensurePage creates, updates, moves or adopts one page, returning its id.
// Parents are guaranteed to appear before children in the action list.
func ensurePage(ctx context.Context, cl Confluence, space, rootPage string, a *planner.Action, pageIDs map[string]string, message string, opts Options, log Log, stats *Stats) (string, error) {
	parentID := rootPage
	if a.Page.Parent != nil {
		pid, ok := pageIDs[a.Page.Parent.RelPath]
		if !ok {
			return "", fmt.Errorf("parent %s has no page id yet", a.Page.Parent.RelPath)
		}
		parentID = pid
	}
	switch a.Kind {
	case planner.Noop:
		log("= %s → %q ok", a.Page.RelPath, a.Page.Title)
		return a.PageID, nil

	case planner.Move:
		page, err := cl.UpdatePage(ctx, a.PageID, space, parentID, a.Page.Title, a.Storage, message+" (move)")
		if err != nil {
			return "", err
		}
		log("> %s → %q (moved from %s, page %s)", a.Page.RelPath, a.Page.Title, a.OldRel, page.ID)
		return page.ID, nil

	case planner.Update:
		page, err := cl.UpdatePage(ctx, a.PageID, space, "", a.Page.Title, a.Storage, message)
		if err != nil {
			return "", err
		}
		log("~ %s → %q (%s)", a.Page.RelPath, a.Page.Title, a.Reason)
		return page.ID, nil

	case planner.Create:
		if opts.Adopt {
			pageID, ok, err := tryAdopt(ctx, cl, space, parentID, a, log)
			if err != nil {
				return "", err
			}
			if ok {
				stats.Created-- // adopted instead of created
				stats.Adopted++
				return pageID, nil
			}
		}
		page, err := cl.CreatePage(ctx, space, parentID, a.Page.Title, a.Storage, message)
		if err != nil {
			return "", err
		}
		log("+ %s → %q (page %s)", a.Page.RelPath, a.Page.Title, page.ID)
		return page.ID, nil
	}
	return "", fmt.Errorf("unknown action kind %q", a.Kind)
}

// tryAdopt finds an existing page with the exact title directly under
// the expected parent and, when the match is unique, updates it instead
// of creating a duplicate.
func tryAdopt(ctx context.Context, cl Confluence, space, parentID string, a *planner.Action, log Log) (pageID string, ok bool, err error) {
	found, err := cl.FindByTitle(ctx, space, a.Page.Title)
	if err != nil {
		return "", false, err
	}
	var candidates []client.Page
	for _, p := range found {
		if p.DirectParentID() == parentID {
			candidates = append(candidates, p)
		}
	}
	if len(candidates) != 1 {
		if len(found) > 0 {
			log("  adopt skipped for %q: %d pages with this title (%d under the expected parent)",
				a.Page.Title, len(found), len(candidates))
		}
		return "", false, nil
	}
	target := candidates[0]
	if _, err := cl.UpdatePage(ctx, target.ID, space, "", a.Page.Title, a.Storage, "svod: adopt"); err != nil {
		return "", false, err
	}
	log("± %s → %q adopted (page %s)", a.Page.RelPath, a.Page.Title, target.ID)
	return target.ID, true, nil
}

// prune archives or deletes orphaned pages, children before parents so
// that parent removal does not cascade onto already-removed children.
// The archive fallback only trashes: keep the recovery option.
func prune(ctx context.Context, cl Confluence, prunes []*planner.Prune, st *state.State, statePath string, mode PruneMode, log Log, stats *Stats) error {
	ordered := make([]*planner.Prune, len(prunes))
	copy(ordered, prunes)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].Rel > ordered[j].Rel }) // deepest first

	ids := make([]string, 0, len(ordered))
	for _, p := range ordered {
		ids = append(ids, p.PageState.PageID)
	}

	switch mode {
	case PruneArchive:
		if err := cl.ArchivePages(ctx, ids); err != nil {
			log("  archive API unavailable (%v), falling back to trash", err)
			for _, p := range ordered {
				if err := cl.TrashPage(ctx, p.PageState.PageID); err != nil {
					return err
				}
			}
		}
	case PruneDelete:
		for _, p := range ordered {
			if err := cl.TrashPage(ctx, p.PageState.PageID); err != nil {
				return err
			}
			if err := cl.PurgePage(ctx, p.PageState.PageID); err != nil {
				return err
			}
		}
	}

	for _, p := range ordered {
		log("- %s (page %s) pruned", p.Rel, p.PageState.PageID)
		delete(st.Pages, p.Rel)
		stats.Pruned++
	}
	return st.Save(statePath)
}

// labelsEqual compares two label lists ignoring order.
func labelsEqual(a, b []string) bool {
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

// syncLabels reconciles page labels with the front-matter: adds missing
// and removes extra global labels.
func syncLabels(ctx context.Context, cl Confluence, pageID string, tracked, desired []string, log Log) error {
	have := map[string]bool{}
	for _, l := range tracked {
		have[l] = true
	}
	want := map[string]bool{}
	for _, l := range desired {
		want[l] = true
	}
	var add, remove []string
	for _, l := range desired {
		if !have[l] {
			add = append(add, l)
		}
	}
	for _, l := range tracked {
		if !want[l] {
			remove = append(remove, l)
		}
	}
	if len(add) > 0 {
		if err := cl.AddLabels(ctx, pageID, add); err != nil {
			return err
		}
		log("  label +%s", strings.Join(add, ", +"))
	}
	for _, l := range remove {
		if err := cl.DeleteLabel(ctx, pageID, l); err != nil {
			return err
		}
		log("  label -%s", l)
	}
	return nil
}

// FormatRootPage renders the numeric root page id as a string ("" if unset).
func FormatRootPage(id int64) string {
	if id == 0 {
		return ""
	}
	return strconv.FormatInt(id, 10)
}
