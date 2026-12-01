// Package walk traverses the documentation directory and produces the
// file tree that mapping turns into a page tree.
package walk

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Node is a directory in the docs tree.
type Node struct {
	// Rel is the directory path relative to the docs root, with "/"
	// separators; "." for the root.
	Rel string
	// Index is the relpath of the directory's README.md or index.md,
	// or "" when the directory has none.
	Index string
	// Files are relpaths of regular .md files that are not the index.
	Files []string
	// Dirs are child directories.
	Dirs []*Node
}

// Walk traverses root and returns its tree. exclude entries are glob
// patterns matched against "/"-separated relative paths; "**" matches
// across directory boundaries ("**/draft/**" excludes a subtree).
func Walk(root string, exclude []string) (*Node, error) {
	matcher, err := newMatcher(exclude)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(root)
	if err != nil {
		return nil, fmt.Errorf("docs dir: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("docs dir %s is not a directory", root)
	}
	return walkDir(root, ".", matcher)
}

func walkDir(abs, rel string, m *matcher) (*Node, error) {
	entries, err := os.ReadDir(abs)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", abs, err)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })

	n := &Node{Rel: rel}
	for _, e := range entries {
		name := e.Name()
		childRel := pathJoin(rel, name)
		if m.excluded(childRel) {
			continue
		}
		if e.IsDir() {
			child, err := walkDir(filepath.Join(abs, name), childRel, m)
			if err != nil {
				return nil, err
			}
			n.Dirs = append(n.Dirs, child)
			continue
		}
		if !strings.HasSuffix(name, ".md") {
			continue // attachments are discovered by the renderer
		}
		switch strings.ToLower(name) {
		case "readme.md":
			n.Index = childRel // README wins over index.md; keep first seen
		case "index.md":
			if n.Index == "" {
				n.Index = childRel
			}
		default:
			n.Files = append(n.Files, childRel)
		}
	}
	// drop branches with no markdown anywhere below (asset folders etc.)
	keep := n.Dirs[:0]
	for _, d := range n.Dirs {
		if hasMarkdown(d) {
			keep = append(keep, d)
		}
	}
	n.Dirs = keep
	return n, nil
}

// hasMarkdown reports whether a subtree contains at least one md file.
func hasMarkdown(n *Node) bool {
	if n.Index != "" || len(n.Files) > 0 {
		return true
	}
	for _, d := range n.Dirs {
		if hasMarkdown(d) {
			return true
		}
	}
	return false
}

func pathJoin(rel, name string) string {
	if rel == "." {
		return name
	}
	return rel + "/" + name
}

// matcher converts glob patterns (with ** support) to regexps.
type matcher struct {
	res []*regexp.Regexp
}

func newMatcher(patterns []string) (*matcher, error) {
	m := &matcher{}
	for _, p := range patterns {
		re, err := globToRegexp(p)
		if err != nil {
			return nil, fmt.Errorf("exclude pattern %q: %w", p, err)
		}
		m.res = append(m.res, re)
	}
	return m, nil
}

func (m *matcher) excluded(rel string) bool {
	for _, re := range m.res {
		if re.MatchString(rel) {
			return true
		}
	}
	return false
}

// globToRegexp compiles a glob with *, ? and ** into an anchored regexp.
// Trailing "/**" also matches the directory itself, so "**/draft/**"
// prunes the draft directory, not only its contents.
func globToRegexp(glob string) (*regexp.Regexp, error) {
	tailAny := strings.HasSuffix(glob, "/**")
	if tailAny {
		glob = strings.TrimSuffix(glob, "/**")
	}
	var b strings.Builder
	b.WriteString(`\A`)
	for i := 0; i < len(glob); i++ {
		c := glob[i]
		switch c {
		case '*':
			if i+1 < len(glob) && glob[i+1] == '*' {
				i++
				// "**/" also matches zero directories: treat as (?:.*/)?,
				// bare "**" as anything.
				if i+1 < len(glob) && glob[i+1] == '/' {
					i++
					b.WriteString(`(?:.*/)?`)
				} else {
					b.WriteString(`.*`)
				}
			} else {
				b.WriteString(`[^/]*`)
			}
		case '?':
			b.WriteString(`[^/]`)
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	if tailAny {
		b.WriteString(`(?:/.*)?`)
	}
	b.WriteString(`\z`)
	return regexp.Compile(b.String())
}
