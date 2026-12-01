// Package render converts Markdown to Confluence storage format (XHTML
// with ac:/ri: macros) via a custom goldmark renderer.
package render

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// Version is the renderer version. Bumping it changes every page hash and
// thus forces a one-time re-upload of all pages after renderer changes.
// v2: GFM alerts and ::: containers → panel macros, <details> → expand.
const Version = 2

// Options carries the per-page rendering context.
type Options struct {
	// PageTitle is the resolved page title; a leading H1 equal to it is
	// dropped from the output.
	PageTitle string
	// FileRel is the "/-separated relpath of the source file ("" for
	// auto-listing pages); relative links resolve against its directory.
	FileRel string
	// TOC prepends a table-of-contents macro (front-matter toc: true).
	TOC bool
	// LinkTitle resolves an md-file or directory relpath to a page title.
	LinkTitle func(targetRel string) (string, bool)
	// ResolveAttachment resolves an attachment reference relative to the
	// page directory: returns the attachment name, absolute source path
	// and sha256 of the content.
	ResolveAttachment func(src string) (name, absPath, sha string, ok bool)
	// Warnings collects non-fatal issues (unknown links, missing files…).
	Warnings *[]string
}

// Attachment is a file to upload to the rendered page.
type Attachment struct {
	Name   string // Confluence attachment name
	Source string // absolute path on disk
	SHA256 string
}

// Result is the rendering outcome for one page.
type Result struct {
	Storage     string
	Attachments []Attachment
}

func (o *Options) warnf(format string, args ...any) {
	if o.Warnings != nil {
		*o.Warnings = append(*o.Warnings, fmt.Sprintf(format, args...))
	}
}

// Hash returns the content hash stored in state: it covers the renderer
// version, the title, the storage markup and the labels, so any change
// forces an update.
func Hash(title, storage string, labels []string) string {
	h := sha256.New()
	fmt.Fprintf(h, "v%d|%s|%s|%s", Version, title, storage, strings.Join(labels, "\x00"))
	return hex.EncodeToString(h.Sum(nil))
}

// SourceHash hashes the raw Markdown source; kept in state for future
// rename detection.
func SourceHash(src []byte) string {
	sum := sha256.Sum256(src)
	return hex.EncodeToString(sum[:])
}

var parserInstance = goldmark.New(
	goldmark.WithExtensions(
		extension.Table,
		extension.Strikethrough,
		extension.TaskList,
		extension.Linkify,
	),
).Parser()

// Render converts one Markdown document to storage format.
func Render(opts Options, src []byte) (Result, error) {
	src = preprocessContainers(src)
	doc := parserInstance.Parse(text.NewReader(src))
	r := &sfRenderer{
		opts:      opts,
		out:       &bytes.Buffer{},
		shaByName: map[string]string{},
		nameBySha: map[string]string{},
	}
	if opts.TOC {
		r.out.WriteString(`<p><ac:structured-macro ac:name="toc"/></p>`)
	}
	rd := renderer.NewRenderer(renderer.WithNodeRenderers(util.Prioritized(r, 1)))
	if err := rd.Render(r.out, src, doc); err != nil {
		return Result{}, err
	}
	return Result{Storage: r.out.String(), Attachments: r.attachments}, nil
}

// AutoListingChild is one entry of an auto-listing: a child page and,
// for directory pages, its own children.
type AutoListingChild struct {
	Title    string
	Children []AutoListingChild
}

// AutoListing renders the content of a directory page without an index
// file: a nested list of links to child pages.
func AutoListing(children []AutoListingChild) string {
	var b strings.Builder
	buildAutoListing(&b, children)
	return b.String()
}

func buildAutoListing(b *strings.Builder, children []AutoListingChild) {
	b.WriteString("<ul>")
	for _, c := range children {
		b.WriteString("<li>")
		writePageLink(b, c.Title, c.Title)
		if len(c.Children) > 0 {
			buildAutoListing(b, c.Children)
		}
		b.WriteString("</li>")
	}
	b.WriteString("</ul>")
}

func writePageLink(b *strings.Builder, title, body string) {
	fmt.Fprintf(b, `<ac:link><ri:page ri:content-title="%s"/><ac:plain-text-link-body><![CDATA[%s]]></ac:plain-text-link-body></ac:link>`,
		xmlEscape(title), cdata(body))
}

// containerOpenRe matches "::: note" container openers; the body until a
// bare ":::" line becomes a GFM alert blockquote.
var containerOpenRe = regexp.MustCompile(`^\s*::: *([A-Za-z]+)\s*$`)

// preprocessContainers rewrites ":::name … :::" fenced containers into
// GFM alert blockquotes ("> [!NAME]") so both syntaxes share one render
// path. Lines inside fenced code blocks are left alone.
func preprocessContainers(src []byte) []byte {
	lines := strings.Split(string(src), "\n")
	out := make([]string, 0, len(lines))
	inContainer, fence := false, ""
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		switch {
		case fence != "":
			out = append(out, line)
			if strings.HasPrefix(trimmed, fence) {
				fence = ""
			}
		case inContainer && trimmed == ":::":
			inContainer = false
		case inContainer && trimmed == "":
			out = append(out, "")
		case inContainer:
			out = append(out, "> "+line)
		case strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~"):
			fence = trimmed[:3]
			out = append(out, line)
		default:
			if m := containerOpenRe.FindStringSubmatch(line); m != nil {
				out = append(out, "> [!"+strings.ToUpper(m[1])+"]")
				inContainer = true
				continue
			}
			out = append(out, line)
		}
	}
	return []byte(strings.Join(out, "\n"))
}

// ---------------------------------------------------------------------------
// escaping helpers

func xmlEscape(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch r {
		case '&':
			b.WriteString("&amp;")
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		case '"':
			b.WriteString("&quot;")
		case '\'':
			b.WriteString("&#39;")
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// cdata makes text safe for embedding inside a CDATA section.
func cdata(s string) string {
	return strings.ReplaceAll(s, "]]>", "]]]]><![CDATA[>")
}
