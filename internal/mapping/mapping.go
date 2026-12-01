// Package mapping turns the walked file tree into a page tree following
// the CONCEPT.md rules: directory → page (README.md > index.md >
// auto-listing), file → child page.
package mapping

import (
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"github.com/ehles/svod/internal/parse"
	"github.com/ehles/svod/internal/walk"
)

// Page is one Confluence page in the target tree.
type Page struct {
	// RelPath is the state key: the source file relpath, or the directory
	// relpath (without trailing slash) for directory pages.
	RelPath string
	// Title is the resolved page title.
	Title string
	// SourceFile is the md file backing the page ("" for auto-listing pages).
	SourceFile string
	// Doc is the parsed source (nil for auto-listing pages).
	Doc *parse.Doc
	// IsDir marks directory pages.
	IsDir bool
	// Weight is the front-matter ordering override (0 = not set).
	Weight int
	// hasWeight distinguishes "weight: 0" from no weight.
	hasWeight bool

	Parent   *Page
	Children []*Page
}

// HasWeight reports whether an explicit front-matter weight is set.
func (p *Page) HasWeight() bool { return p.hasWeight }

// DirRel is the directory part of RelPath with "/" separators ("." for root).
func (p *Page) DirRel() string {
	d := path.Dir(p.RelPath)
	return d
}

// Flat returns the pages of the subtree in push order: parents first,
// then children in sibling order.
func (p *Page) Flat() []*Page {
	out := []*Page{p}
	for _, c := range p.Children {
		out = append(out, c.Flat()...)
	}
	return out
}

// Build maps a walk tree plus parsed docs to a page tree. It returns an
// error listing all file-vs-directory conflicts (guide.md next to guide/).
func Build(root *walk.Node, docs map[string]*parse.Doc, rootTitle string) (*Page, error) {
	var conflicts []string
	b := &builder{docs: docs}
	p := b.buildDir(root, rootTitle)
	b.detectConflicts(root)
	for _, c := range b.conflicts {
		conflicts = append(conflicts, c)
	}
	if len(conflicts) > 0 {
		return nil, fmt.Errorf("file/directory conflicts (merging is not supported yet):\n  %s",
			strings.Join(conflicts, "\n  "))
	}
	return p, nil
}

type builder struct {
	docs      map[string]*parse.Doc
	conflicts []string
}

func (b *builder) detectConflicts(root *walk.Node) {
	var rec func(n *walk.Node)
	rec = func(n *walk.Node) {
		dirNames := map[string]bool{}
		for _, d := range n.Dirs {
			dirNames[strings.ToLower(path.Base(d.Rel))] = true
		}
		for _, f := range n.Files {
			base := strings.ToLower(strings.TrimSuffix(path.Base(f), ".md"))
			if base == "index" || base == "readme" {
				continue
			}
			if dirNames[base] {
				b.conflicts = append(b.conflicts,
					fmt.Sprintf("%s and the directory %s/: rename one or merge them", f, base))
			}
		}
		for _, d := range n.Dirs {
			rec(d)
		}
	}
	rec(root)
}

// buildDir builds the page for one directory and recursively its children.
func (b *builder) buildDir(n *walk.Node, rootTitle string) *Page {
	p := &Page{IsDir: true, RelPath: n.Rel}
	if n.Index != "" {
		doc := b.docs[n.Index]
		p.SourceFile = n.Index
		p.Doc = doc
		p.RelPath = n.Rel
		p.Title = resolveTitle(doc, humanize(path.Base(n.Rel)))
		if doc != nil && doc.Meta.Weight != nil {
			p.Weight, p.hasWeight = *doc.Meta.Weight, true
		}
	} else {
		base := path.Base(n.Rel)
		if n.Rel == "." && rootTitle != "" {
			base = rootTitle
		}
		p.Title = humanize(base)
	}

	for _, f := range n.Files {
		doc := b.docs[f]
		child := &Page{
			RelPath:    f,
			SourceFile: f,
			Doc:        doc,
			Title:      resolveTitle(doc, humanize(fileBase(f))),
		}
		if doc != nil && doc.Meta.Weight != nil {
			child.Weight, child.hasWeight = *doc.Meta.Weight, true
		}
		p.Children = append(p.Children, child)
	}
	for _, d := range n.Dirs {
		p.Children = append(p.Children, b.buildDir(d, ""))
	}
	sortChildren(p.Children)
	for _, c := range p.Children {
		c.Parent = p
	}
	return p
}

// sortChildren orders pages: explicit weight first (ascending), then
// natural sort of the base name.
func sortChildren(children []*Page) {
	sort.SliceStable(children, func(i, j int) bool {
		a, b := children[i], children[j]
		if a.hasWeight != b.hasWeight {
			return a.hasWeight // weighted pages float to the front
		}
		if a.hasWeight && a.Weight != b.Weight {
			return a.Weight < b.Weight
		}
		return NaturalLess(sortKey(a), sortKey(b))
	})
}

// sortKey is the natural-sort key of a page: the file base name without
// extension, or the directory base name. Numeric prefixes stay in the key
// so "02-" sorts after "01-" but is stripped from the title.
func sortKey(p *Page) string {
	if p.SourceFile != "" {
		return fileBase(p.SourceFile)
	}
	return path.Base(p.RelPath)
}

var nnPrefix = regexp.MustCompile(`^\d+[-_. ]+`)

// fileBase is the base name of an md file without the extension.
func fileBase(rel string) string {
	base := path.Base(rel)
	return strings.TrimSuffix(base, ".md")
}

// resolveTitle applies: front-matter title > first H1 > fallback.
func resolveTitle(doc *parse.Doc, fallback string) string {
	if doc == nil {
		return fallback
	}
	if doc.Meta.Title != "" {
		return doc.Meta.Title
	}
	if doc.FirstH1 != "" {
		return doc.FirstH1
	}
	return fallback
}

// acronyms kept uppercase when humanizing file names.
var acronyms = map[string]bool{
	"api": true, "aws": true, "cdn": true, "ci": true, "cli": true, "cpu": true,
	"css": true, "csv": true, "dns": true, "faq": true, "gcp": true, "grpc": true,
	"html": true, "http": true, "https": true, "id": true, "ids": true, "ip": true,
	"json": true, "oauth": true, "os": true, "qa": true, "rest": true, "rpc": true,
	"sdk": true, "sso": true, "sql": true, "ssl": true, "sre": true, "tcp": true,
	"tls": true, "udp": true, "ui": true, "uuid": true, "url": true, "uri": true,
	"xml": true, "yaml": true,
}

// humanize turns a file or directory base name into a page title:
// "01-getting-started" → "Getting Started", "faq" → "FAQ".
func humanize(base string) string {
	base = nnPrefix.ReplaceAllString(base, "")
	base = strings.NewReplacer("-", " ", "_", " ").Replace(base)
	fields := strings.Fields(base)
	for i, f := range fields {
		if acronyms[strings.ToLower(f)] {
			fields[i] = strings.ToUpper(f)
		} else {
			fields[i] = capitalize(f)
		}
	}
	if len(fields) == 0 {
		return ""
	}
	return strings.Join(fields, " ")
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	r := []rune(s)
	r[0] = unicode.ToUpper(r[0])
	return string(r)
}

// Humanize turns a file or directory base name into a page title:
// "01-getting-started" → "Getting Started", "faq" → "FAQ".
func Humanize(base string) string { return humanize(base) }

// NaturalLess compares strings chunk-wise so that "a2" < "a10".
func NaturalLess(a, b string) bool {
	chunksA, chunksB := splitChunks(a), splitChunks(b)
	for i := 0; i < len(chunksA) && i < len(chunksB); i++ {
		ca, cb := chunksA[i], chunksB[i]
		da, db := isDigit(ca[0]), isDigit(cb[0])
		if da != db {
			return da // digits sort before letters
		}
		if da {
			na, nb := trimLeadingZeros(ca), trimLeadingZeros(cb)
			if len(na) != len(nb) {
				return len(na) < len(nb)
			}
			if na != nb {
				return na < nb
			}
			continue // equal numbers, shorter original chunk first
		}
		la, lb := strings.ToLower(ca), strings.ToLower(cb)
		if la != lb {
			return la < lb
		}
	}
	return len(chunksA) < len(chunksB)
}

func splitChunks(s string) []string {
	var out []string
	for i := 0; i < len(s); {
		j := i + 1
		digit := isDigit(s[i])
		for j < len(s) && isDigit(s[j]) == digit {
			j++
		}
		out = append(out, s[i:j])
		i = j
	}
	return out
}

func trimLeadingZeros(s string) string {
	i := 0
	for i < len(s)-1 && s[i] == '0' {
		i++
	}
	return s[i:]
}

func isDigit(b byte) bool { return b >= '0' && b <= '9' }
