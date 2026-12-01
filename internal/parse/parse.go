// Package parse extracts front-matter and document metadata from Markdown
// sources. The Markdown AST itself is built later by the renderer; this
// package only needs a cheap line scan for the first H1.
package parse

import (
	"bytes"
	"fmt"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// Meta is the front-matter a document may carry. Keys svod does not
// know are not an error — front-matter is also written for other tools
// (slide decks, static-site generators). They land in Extra so a typo in
// a supported key (lables, wieght) can still be reported.
type Meta struct {
	Title  string   `yaml:"title"`
	Labels []string `yaml:"labels"`
	Weight *int     `yaml:"weight"`
	TOC    bool     `yaml:"toc"`

	Extra map[string]any `yaml:",inline"` // keys svod ignores
}

// Doc is a parsed Markdown source.
type Doc struct {
	Meta    Meta
	Body    []byte // source without the front-matter block
	FirstH1 string // text of the first "# " heading, "" if none
}

var h1Re = regexp.MustCompile(`^#\s+(.+?)\s*#*\s*$`)

// Parse splits an optional YAML front-matter block off the source and
// scans for the first ATX H1.
func Parse(src []byte) (*Doc, error) {
	d := &Doc{}
	body := src
	if fm, rest, ok := splitFrontMatter(src); ok {
		var meta Meta
		dec := yaml.NewDecoder(bytes.NewReader(fm))
		if err := dec.Decode(&meta); err != nil {
			return nil, fmt.Errorf("front-matter: %w", err)
		}
		d.Meta = meta
		body = rest
	}
	d.Body = body
	d.FirstH1 = scanFirstH1(body)
	return d, nil
}

// splitFrontMatter returns the YAML block between leading --- and --- lines
// and the rest of the source.
func splitFrontMatter(src []byte) (fm, rest []byte, ok bool) {
	if !bytes.HasPrefix(src, []byte("---\n")) {
		return nil, nil, false
	}
	lines := bytes.SplitN(src, []byte("\n"), -1)
	for i := 1; i < len(lines); i++ {
		line := bytes.TrimRight(lines[i], "\r")
		if bytes.Equal(line, []byte("---")) || bytes.Equal(line, []byte("...")) {
			fm := bytes.Join(lines[1:i], []byte("\n"))
			rest := bytes.Join(lines[i+1:], []byte("\n"))
			return fm, rest, true
		}
	}
	return nil, nil, false
}

// scanFirstH1 finds the first ATX level-1 heading in the body. Fenced code
// blocks are skipped so that a `# comment` inside code is not picked up.
func scanFirstH1(body []byte) string {
	inFence := false
	for _, raw := range strings.Split(string(body), "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		if m := h1Re.FindStringSubmatch(line); m != nil {
			return stripInlineMarkup(m[1])
		}
	}
	return ""
}

// stripInlineMarkup removes emphasis and code markers from a heading line
// for title purposes.
func stripInlineMarkup(s string) string {
	for _, pair := range [][2]string{{"**", ""}, {"__", ""}, {"*", ""}, {"_", ""}, {"`", ""}, {"~~", ""}} {
		s = strings.ReplaceAll(s, pair[0], pair[1])
	}
	return strings.TrimSpace(s)
}
