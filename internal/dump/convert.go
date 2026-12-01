// Package dump exports a Confluence page subtree back to a Markdown
// tree: pages become directories (README.md) or files, attachments are
// downloaded, storage format is converted to Markdown for the subset
// svod itself renders.
package dump

import (
	"encoding/xml"
	"fmt"
	"strings"
)

// node is one element of the parsed storage-format tree.
type node struct {
	name     string // "p", "h2", "ac:structured-macro", "" for text
	attrs    map[string]string
	text     string // for text nodes
	children []*node
}

// Convert transforms storage format into Markdown. linkTarget maps a
// page title to a relative markdown path (pages outside the dump have
// no entry); attachments maps an attachment name to a relative file path.
func Convert(storage string, linkTarget func(title string) (string, bool), attachments map[string]string) (string, error) {
	root, err := parseXML(storage)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	convertChildren(&b, root.children, linkTarget, attachments, "")
	return strings.TrimSpace(b.String()) + "\n", nil
}

// parseXML parses the storage format into a node tree with a synthetic
// root. Confluence storage is well-formed XHTML; Strict=false plus the
// HTML entity table keeps hand-edited pages working. AutoClose must stay
// off: HTML void rules would self-close <ac:link> ("link" is a void
// HTML element).
func parseXML(s string) (*node, error) {
	dec := xml.NewDecoder(strings.NewReader(s))
	dec.Strict = false
	dec.Entity = xml.HTMLEntity
	root := &node{}
	stack := []*node{root}
	for {
		tok, err := dec.Token()
		if err != nil {
			if err.Error() == "EOF" {
				return root, nil
			}
			return nil, fmt.Errorf("parse storage: %w", err)
		}
		cur := stack[len(stack)-1]
		switch t := tok.(type) {
		case xml.StartElement:
			attrs := map[string]string{}
			for _, a := range t.Attr {
				attrs[attrName(a.Name)] = a.Value
			}
			n := &node{name: elemName(t.Name), attrs: attrs}
			cur.children = append(cur.children, n)
			stack = append(stack, n)
		case xml.EndElement:
			if len(stack) > 1 {
				stack = stack[:len(stack)-1]
			}
		case xml.CharData:
			n := &node{text: string(t)}
			cur.children = append(cur.children, n)
		case xml.Comment:
			// skip
		}
	}
}

// elemName keeps the namespace prefix: "ac:structured-macro", "ri:page",
// "p" for unprefixed elements (Go's xml.Name.Local drops the prefix).
func elemName(n xml.Name) string {
	if n.Space == "" {
		return n.Local
	}
	return n.Space + ":" + n.Local
}

// attrName drops attribute prefixes: lookups use local names ("name",
// "filename", "content-title").
func attrName(n xml.Name) string { return n.Local }

func (n *node) attr(k string) string {
	if n.attrs == nil {
		return ""
	}
	return n.attrs[k]
}

// innerText concatenates the text content of a subtree.
func (n *node) innerText() string {
	var b strings.Builder
	var rec func(*node)
	rec = func(x *node) {
		if x.name == "" {
			b.WriteString(x.text)
			return
		}
		for _, c := range x.children {
			rec(c)
		}
	}
	rec(n)
	return b.String()
}

func textOf(children []*node) string {
	var b strings.Builder
	for _, c := range children {
		if c.name == "" {
			b.WriteString(c.text)
		}
	}
	return b.String()
}

// inline converts inline content (text, emphasis, links) to markdown.
func inline(children []*node, linkTarget func(string) (string, bool), attachments map[string]string) string {
	var b strings.Builder
	var rec func(*node)
	rec = func(n *node) {
		switch n.name {
		case "":
			b.WriteString(escapeMD(n.text))
		case "strong", "b":
			b.WriteString("**" + inlineKids(n, linkTarget, attachments) + "**")
		case "em", "i":
			b.WriteString("*" + inlineKids(n, linkTarget, attachments) + "*")
		case "del", "s", "strike":
			b.WriteString("~~" + inlineKids(n, linkTarget, attachments) + "~~")
		case "code":
			b.WriteString("`" + textOf(n.children) + "`")
		case "br":
			b.WriteString("  \n")
		case "a":
			href := n.attr("href")
			body := inlineKids(n, linkTarget, attachments)
			if href == "" {
				b.WriteString(body)
				return
			}
			b.WriteString("[" + body + "](" + href + ")")
		case "ac:image":
			imgMacro(n, attachments, &b)
		case "ac:link":
			linkMacro(n, linkTarget, attachments, &b)
		default:
			b.WriteString(inlineKids(n, linkTarget, attachments))
		}
	}
	for _, c := range children {
		rec(c)
	}
	return b.String()
}

func inlineKids(n *node, linkTarget func(string) (string, bool), attachments map[string]string) string {
	return inline(n.children, linkTarget, attachments)
}

// imgMacro renders ac:image (attachment or url).
func imgMacro(n *node, attachments map[string]string, b *strings.Builder) {
	for _, c := range n.children {
		if c.name == "ri:attachment" {
			name := c.attr("filename")
			if path, ok := attachments[name]; ok {
				fmt.Fprintf(b, "![%s](%s)", name, path)
			} else {
				fmt.Fprintf(b, "![%s](%s)", name, name)
			}
			return
		}
		if c.name == "ri:url" {
			fmt.Fprintf(b, "![image](%s)", c.attr("value"))
			return
		}
	}
}

// linkMacro renders ac:link to a page or attachment.
func linkMacro(n *node, linkTarget func(string) (string, bool), attachments map[string]string, b *strings.Builder) {
	body := ""
	for _, c := range n.children {
		if c.name == "ac:plain-text-link-body" {
			body = c.innerText()
		}
	}
	for _, c := range n.children {
		if c.name == "ri:page" {
			title := c.attr("content-title")
			if path, ok := linkTarget(title); ok {
				fmt.Fprintf(b, "[%s](%s)", body, path)
				return
			}
			fmt.Fprintf(b, "**%s** (page outside the dump: %s)", body, title)
			return
		}
		if c.name == "ri:attachment" {
			name := c.attr("filename")
			if path, ok := attachments[name]; ok {
				fmt.Fprintf(b, "[%s](%s)", body, path)
				return
			}
			fmt.Fprintf(b, "[%s](%s)", body, name)
			return
		}
	}
	b.WriteString(body)
}

// escapeMD escapes markdown-significant characters in plain text runs.
func escapeMD(s string) string {
	if strings.ContainsAny(s, "*_`[]") {
		var b strings.Builder
		for _, r := range s {
			switch r {
			case '*', '_', '`', '[', ']':
				b.WriteByte('\\')
			}
			b.WriteRune(r)
		}
		return b.String()
	}
	return s
}

// convertChildren renders block-level nodes.
func convertChildren(b *strings.Builder, children []*node, linkTarget func(string) (string, bool), attachments map[string]string, listPrefix string) {
	for _, n := range children {
		if n.name == "" {
			s := strings.TrimSpace(n.text)
			if s != "" {
				b.WriteString(escapeMD(s) + "\n\n")
			}
			continue
		}
		block(b, n, linkTarget, attachments, listPrefix)
	}
}

func block(b *strings.Builder, n *node, linkTarget func(string) (string, bool), attachments map[string]string, listPrefix string) {
	switch n.name {
	case "h1", "h2", "h3", "h4", "h5", "h6":
		level := int(n.name[1] - '0')
		b.WriteString(strings.Repeat("#", level) + " " + inline(n.children, linkTarget, attachments) + "\n\n")
	case "p":
		b.WriteString(inline(n.children, linkTarget, attachments) + "\n\n")
	case "ul", "ol":
		list(b, n, linkTarget, attachments, listPrefix, n.name == "ol")
	case "blockquote":
		var inner strings.Builder
		convertChildren(&inner, n.children, linkTarget, attachments, "")
		for _, line := range strings.Split(strings.TrimRight(inner.String(), "\n"), "\n") {
			b.WriteString("> " + line + "\n")
		}
		b.WriteString("\n")
	case "hr":
		b.WriteString("---\n\n")
	case "pre":
		b.WriteString("```\n" + textOf(n.children) + "```\n\n")
	case "table":
		table(b, n, linkTarget, attachments)
	case "ac:task-list":
		taskList(b, n, linkTarget, attachments)
	case "ac:structured-macro":
		structuredMacro(b, n, linkTarget, attachments)
	case "ac:parameter", "ac:rich-text-body", "ac:plain-text-body", "ac:plain-text-link-body", "ri:page", "ri:attachment", "ri:url":
		// handled by their parent macros
	default:
		convertChildren(b, n.children, linkTarget, attachments, listPrefix)
	}
}

// inlineNodes are the elements handled by inline() rather than block().
var inlineNodes = map[string]bool{
	"": true, "strong": true, "b": true, "em": true, "i": true,
	"del": true, "s": true, "strike": true, "code": true, "br": true,
	"a": true, "span": true, "ac:image": true, "ac:link": true,
}

func list(b *strings.Builder, n *node, linkTarget func(string) (string, bool), attachments map[string]string, prefix string, ordered bool) {
	idx := 0
	for _, item := range n.children {
		if item.name != "li" {
			continue
		}
		idx++
		marker := "- "
		if ordered {
			marker = fmt.Sprintf("%d. ", idx)
		}
		var inlineBuf strings.Builder
		var subs []*node
		for _, c := range item.children {
			if c.name == "ul" || c.name == "ol" {
				subs = append(subs, c)
				continue
			}
			if inlineNodes[c.name] {
				inlineBuf.WriteString(inline([]*node{c}, linkTarget, attachments))
				continue
			}
			block(&inlineBuf, c, linkTarget, attachments, "")
		}
		text := strings.TrimRight(inlineBuf.String(), "\n")
		for j, line := range strings.Split(text, "\n") {
			if line == "" {
				continue
			}
			if j == 0 {
				b.WriteString(prefix + marker + line + "\n")
			} else {
				b.WriteString(prefix + "   " + line + "\n")
			}
		}
		for _, sub := range subs {
			list(b, sub, linkTarget, attachments, prefix+"   ", sub.name == "ol")
		}
	}
	b.WriteString("\n")
}

func taskList(b *strings.Builder, n *node, linkTarget func(string) (string, bool), attachments map[string]string) {
	for _, task := range n.children {
		if task.name != "ac:task" {
			continue
		}
		status, body := " ", ""
		for _, c := range task.children {
			if c.name == "ac:task-status" {
				if c.innerText() == "complete" {
					status = "x"
				}
			}
			if c.name == "ac:task-body" {
				body = inline(c.children, linkTarget, attachments)
			}
		}
		b.WriteString("- [" + status + "] " + body + "\n")
	}
	b.WriteString("\n")
}

func table(b *strings.Builder, n *node, linkTarget func(string) (string, bool), attachments map[string]string) {
	var rows [][]string
	for _, row := range n.children {
		if row.name != "tr" && row.name != "tbody" {
			continue
		}
		if row.name == "tbody" {
			for _, r := range row.children {
				if r.name == "tr" {
					rows = append(rows, tableRow(r, linkTarget, attachments))
				}
			}
			continue
		}
		rows = append(rows, tableRow(row, linkTarget, attachments))
	}
	if len(rows) == 0 {
		return
	}
	cols := 0
	for _, r := range rows {
		if len(r) > cols {
			cols = len(r)
		}
	}
	writeRow := func(r []string) {
		cells := make([]string, cols)
		copy(cells, r)
		for i, c := range cells {
			cells[i] = strings.ReplaceAll(strings.TrimSpace(c), "|", "\\|")
		}
		b.WriteString("| " + strings.Join(cells, " | ") + " |\n")
	}
	writeRow(rows[0])
	b.WriteString("|" + strings.Repeat(" --- |", cols) + "\n")
	for _, r := range rows[1:] {
		writeRow(r)
	}
	b.WriteString("\n")
}

func tableRow(row *node, linkTarget func(string) (string, bool), attachments map[string]string) []string {
	var cells []string
	for _, c := range row.children {
		if c.name == "td" || c.name == "th" {
			cells = append(cells, inline(c.children, linkTarget, attachments))
		}
	}
	return cells
}

var macroToAlert = map[string]string{
	"info": "NOTE", "note": "IMPORTANT", "tip": "TIP", "warning": "WARNING",
}

// structuredMacro renders code/panel/expand/toc macros.
func structuredMacro(b *strings.Builder, n *node, linkTarget func(string) (string, bool), attachments map[string]string) {
	kind := n.attr("name")
	switch kind {
	case "code":
		lang := ""
		var body string
		for _, c := range n.children {
			switch c.name {
			case "ac:parameter":
				if c.attr("name") == "language" {
					lang = c.innerText()
				}
			case "ac:plain-text-body":
				body = c.innerText()
			}
		}
		b.WriteString("```" + lang + "\n" + body + "```\n\n")
	case "info", "note", "tip", "warning":
		var body strings.Builder
		for _, c := range n.children {
			if c.name == "ac:rich-text-body" {
				convertChildren(&body, c.children, linkTarget, attachments, "")
			}
		}
		b.WriteString("> [!" + macroToAlert[kind] + "]\n")
		for _, line := range strings.Split(strings.TrimRight(body.String(), "\n"), "\n") {
			b.WriteString("> " + line + "\n")
		}
		b.WriteString("\n")
	case "expand":
		title := "Details"
		var body strings.Builder
		for _, c := range n.children {
			switch c.name {
			case "ac:parameter":
				if c.attr("name") == "title" {
					title = c.innerText()
				}
			case "ac:rich-text-body":
				convertChildren(&body, c.children, linkTarget, attachments, "")
			}
		}
		b.WriteString("<details>\n<summary>" + title + "</summary>\n\n" + body.String() + "</details>\n\n")
	case "toc":
		// dropped; add `toc: true` front-matter manually if needed
	default:
		// unknown macro: keep the body content
		for _, c := range n.children {
			if c.name == "ac:rich-text-body" {
				convertChildren(b, c.children, linkTarget, attachments, "")
			}
		}
	}
}
