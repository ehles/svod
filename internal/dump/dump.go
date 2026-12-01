package dump

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/ehles/svod/internal/client"
)

// Client is the Confluence surface dump needs.
type Client interface {
	GetPageWithBody(ctx context.Context, id string) (*client.Page, error)
	ChildPages(ctx context.Context, id string) ([]client.Page, error)
	Attachments(ctx context.Context, id string) ([]client.AttachmentRef, error)
	Download(ctx context.Context, apiPath string) ([]byte, error)
}

// treeNode is a fetched page with its children.
type treeNode struct {
	Page     *client.Page
	Children []*treeNode
}

// Run exports the subtree rooted at pageID into dir: pages with children
// become directories with README.md, leaves become files; attachments
// are downloaded next to their page.
func Run(ctx context.Context, cl Client, pageID, dir string, log func(format string, args ...any)) error {
	if log == nil {
		log = func(string, ...any) {}
	}
	root, err := fetchTree(ctx, cl, pageID)
	if err != nil {
		return err
	}

	// pass 1: assign paths (relative to dir)
	paths := map[*treeNode]string{} // node -> relpath of the md file
	used := map[string]map[string]bool{}
	assignPaths(root, "", paths, used)

	// title -> relpath for page links
	byTitle := map[string]string{}
	for n, rel := range paths {
		byTitle[n.Page.Title] = rel
	}

	// pass 2: attachments and files
	return writeNode(ctx, cl, root, dir, paths, byTitle, log)
}

// fetchTree loads a page and its descendants. ChildPages already
// expands body.storage, so only the root needs a separate fetch.
func fetchTree(ctx context.Context, cl Client, id string) (*treeNode, error) {
	page, err := cl.GetPageWithBody(ctx, id)
	if err != nil {
		return nil, err
	}
	return fetchChildren(ctx, cl, page)
}

func fetchChildren(ctx context.Context, cl Client, page *client.Page) (*treeNode, error) {
	n := &treeNode{Page: page}
	kids, err := cl.ChildPages(ctx, page.ID)
	if err != nil {
		return nil, err
	}
	for i := range kids {
		child, err := fetchChildren(ctx, cl, &kids[i])
		if err != nil {
			return nil, err
		}
		n.Children = append(n.Children, child)
	}
	return n, nil
}

// assignPaths computes the md-file relpath of every node: pages with
// children become <dir>/README.md, leaves become <dir>.md under their
// parent directory. Slugs are unique per directory.
func assignPaths(n *treeNode, dir string, paths map[*treeNode]string, used map[string]map[string]bool) {
	base := slugify(n.Page.Title)
	if base == "" {
		base = "page"
	}
	if used[dir] == nil {
		used[dir] = map[string]bool{}
	}
	slug := base
	for i := 2; used[dir][slug]; i++ {
		slug = fmt.Sprintf("%s-%d", base, i)
	}
	used[dir][slug] = true

	if len(n.Children) > 0 {
		sub := path.Join(dir, slug)
		paths[n] = path.Join(sub, "README.md")
		for _, c := range n.Children {
			assignPaths(c, sub, paths, used)
		}
		return
	}
	paths[n] = path.Join(dir, slug+".md")
}

// slugify turns a title into a filesystem-friendly, URL-friendly slug.
func slugify(title string) string {
	var b strings.Builder
	lastDash := true // trim leading
	for _, r := range strings.ToLower(title) {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
			lastDash = false
		default:
			if !lastDash {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}
	return strings.Trim(b.String(), "-")
}

// writeNode downloads attachments, converts the body and writes the md
// file, then recurses into children.
func writeNode(ctx context.Context, cl Client, n *treeNode, dir string, paths map[*treeNode]string, byTitle map[string]string, log func(string, ...any)) error {
	rel := paths[n]
	absDir := filepath.Join(dir, path.Dir(rel))
	if err := os.MkdirAll(absDir, 0o755); err != nil {
		return err
	}

	// attachments land next to the md file
	attachments := map[string]string{} // name -> path relative to the md file
	refs, err := cl.Attachments(ctx, n.Page.ID)
	if err != nil {
		return fmt.Errorf("attachments of %s: %w", n.Page.Title, err)
	}
	for _, ref := range refs {
		content, err := cl.Download(ctx, ref.Links.Download)
		if err != nil {
			return err
		}
		abs := filepath.Join(absDir, ref.Title)
		if err := os.WriteFile(abs, content, 0o644); err != nil {
			return err
		}
		attachments[ref.Title] = ref.Title
		log("  attachment %s (%d bytes)", ref.Title, len(content))
	}

	myDir := path.Dir(rel)
	linkTarget := func(title string) (string, bool) {
		target, ok := byTitle[title]
		if !ok {
			return "", false
		}
		return relLink(myDir, target), true
	}

	storage := ""
	if n.Page.Body != nil {
		storage = n.Page.Body.Storage.Value
	}
	md, err := Convert(storage, linkTarget, attachments)
	if err != nil {
		return fmt.Errorf("convert %s: %w", n.Page.Title, err)
	}
	// the page title becomes the leading H1 (svod drops it on push)
	md = "# " + strings.ReplaceAll(n.Page.Title, "\n", " ") + "\n\n" + md

	abs := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.WriteFile(abs, []byte(md), 0o644); err != nil {
		return err
	}
	log("%s → %s (%d children, %d attachments)", n.Page.Title, rel, len(n.Children), len(refs))

	for _, c := range n.Children {
		if err := writeNode(ctx, cl, c, dir, paths, byTitle, log); err != nil {
			return err
		}
	}
	return nil
}

// relLink computes a markdown-relative link from the directory `from`
// ("." or "guide" or "a/b") to the file `to` ("guide/install.md").
func relLink(from, to string) string {
	var fromDirs []string
	if from != "." {
		fromDirs = strings.Split(from, "/")
	}
	toParts := strings.Split(to, "/")
	toDirs, file := toParts[:len(toParts)-1], toParts[len(toParts)-1]

	common := 0
	for common < len(fromDirs) && common < len(toDirs) && fromDirs[common] == toDirs[common] {
		common++
	}
	ups := len(fromDirs) - common
	downs := append([]string{}, toDirs[common:]...)
	downs = append(downs, file)
	if ups == 0 {
		return strings.Join(downs, "/")
	}
	return strings.Repeat("../", ups) + strings.Join(downs, "/")
}
