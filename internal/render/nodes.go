package render

import (
	"bytes"
	"fmt"
	"io"
	"path"
	"regexp"
	"strings"

	"github.com/yuin/goldmark/ast"
	east "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/util"
)

// sfRenderer is the storage-format NodeRenderer. All output goes through
// r.out (the top of a buffer stack) so link bodies can be captured for
// CDATA embedding.
type sfRenderer struct {
	opts Options
	out  *bytes.Buffer

	stack []*bytes.Buffer // capture stack for link bodies

	attachments []Attachment
	shaByName   map[string]string // attachment name -> sha
	nameBySha   map[string]string // sha -> canonical name (dedup)

	taskID         int
	seenFirstH1    bool
	droppedH1      *ast.Heading
	alertSkipUntil int        // suppress text nodes starting before this offset
	links          []linkInfo // stack of open link classifications
}

var _ renderer.NodeRenderer = (*sfRenderer)(nil)

// RegisterFuncs registers the renderer for all supported node kinds.
func (r *sfRenderer) RegisterFuncs(reg renderer.NodeRendererFuncRegisterer) {
	// blocks
	reg.Register(ast.KindDocument, r.renderPassthrough)
	reg.Register(ast.KindParagraph, r.renderParagraph)
	reg.Register(ast.KindTextBlock, r.renderPassthrough)
	reg.Register(ast.KindHeading, r.renderHeading)
	reg.Register(ast.KindThematicBreak, r.renderThematicBreak)
	reg.Register(ast.KindCodeBlock, r.renderCodeBlock)
	reg.Register(ast.KindFencedCodeBlock, r.renderCodeBlock)
	reg.Register(ast.KindBlockquote, r.renderBlockquote)
	reg.Register(ast.KindHTMLBlock, r.renderHTMLBlock)
	reg.Register(ast.KindList, r.renderList)
	reg.Register(ast.KindListItem, r.renderListItem)
	// tables (GFM)
	reg.Register(east.KindTable, r.renderTable)
	reg.Register(east.KindTableHeader, r.renderTableRow) // header holds cells directly
	reg.Register(east.KindTableRow, r.renderTableRow)
	reg.Register(east.KindTableCell, r.renderTableCell)
	// inlines
	reg.Register(ast.KindText, r.renderText)
	reg.Register(ast.KindString, r.renderText)
	reg.Register(ast.KindCodeSpan, r.renderCodeSpan)
	reg.Register(ast.KindEmphasis, r.renderEmphasis)
	reg.Register(ast.KindLink, r.renderLink)
	reg.Register(ast.KindAutoLink, r.renderAutoLink)
	reg.Register(ast.KindImage, r.renderImage)
	reg.Register(ast.KindRawHTML, r.renderRawHTML)
	reg.Register(east.KindStrikethrough, r.renderStrikethrough)
	reg.Register(east.KindTaskCheckBox, r.renderTaskCheckBox)
}

func (r *sfRenderer) printf(format string, args ...any) {
	fmt.Fprintf(r.out, format, args...)
}

func (r *sfRenderer) writeString(s string) { r.out.WriteString(s) }

// pushCapture redirects output to a fresh buffer; popCapture returns it.
func (r *sfRenderer) pushCapture() {
	r.stack = append(r.stack, r.out)
	r.out = &bytes.Buffer{}
}

func (r *sfRenderer) popCapture() string {
	s := r.out.String()
	r.out = r.stack[len(r.stack)-1]
	r.stack = r.stack[:len(r.stack)-1]
	return s
}

// ---------------------------------------------------------------------------
// blocks

func (r *sfRenderer) renderPassthrough(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	return ast.WalkContinue, nil
}

func (r *sfRenderer) renderParagraph(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if entering {
		r.writeString("<p>")
	} else {
		r.writeString("</p>\n")
	}
	return ast.WalkContinue, nil
}

func (r *sfRenderer) renderHeading(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	n := node.(*ast.Heading)
	if n.Level == 1 && entering && !r.seenFirstH1 {
		r.seenFirstH1 = true
		title := strings.TrimSpace(string(n.Text(source)))
		if title != "" && strings.EqualFold(title, strings.TrimSpace(r.opts.PageTitle)) {
			// First H1 duplicating the page title: drop it entirely.
			r.droppedH1 = n
			return ast.WalkSkipChildren, nil
		}
	}
	if r.droppedH1 == node {
		r.droppedH1 = nil
		return ast.WalkSkipChildren, nil
	}
	if entering {
		r.printf("<h%d>", n.Level)
	} else {
		r.printf("</h%d>\n", n.Level)
	}
	return ast.WalkContinue, nil
}

func (r *sfRenderer) renderThematicBreak(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if entering {
		r.writeString("<hr/>\n")
	}
	return ast.WalkSkipChildren, nil
}

// alertKinds maps GFM alert markers to Confluence panel macros.
var alertKinds = map[string]string{
	"note":      "info",
	"info":      "info",
	"tip":       "tip",
	"important": "note",
	"warning":   "warning",
	"caution":   "warning",
	"danger":    "warning",
}

// alertMarkerRe matches the "[!NOTE]" first line of a GFM alert.
var alertMarkerRe = regexp.MustCompile(`^\[!(\w+)\]$`)

// alertMacro detects a GFM alert blockquote (first content line
// "[!NOTE]" etc.) and returns the Confluence macro name plus the end
// offset of the marker line (inline parsing may split the marker across
// several text nodes, so the line is read from block-level segments).
func (r *sfRenderer) alertMacro(node ast.Node, source []byte) (macro string, markerStop int) {
	first := node.FirstChild()
	if first == nil {
		return "", -1
	}
	lines := first.Lines()
	if lines.Len() == 0 {
		return "", -1
	}
	firstLine := lines.At(0)
	m := alertMarkerRe.FindStringSubmatch(strings.TrimSpace(string(firstLine.Value(source))))
	if m == nil {
		return "", -1
	}
	name, ok := alertKinds[strings.ToLower(m[1])]
	if !ok {
		return "", -1
	}
	return name, int(firstLine.Stop)
}

func (r *sfRenderer) renderBlockquote(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if macro, markerStop := r.alertMacro(node, source); macro != "" {
		if entering {
			r.printf(`<ac:structured-macro ac:name="%s" ac:schema-version="1"><ac:rich-text-body>`+"\n", macro)
			r.alertSkipUntil = markerStop
		} else {
			r.writeString("</ac:rich-text-body></ac:structured-macro>\n")
		}
		return ast.WalkContinue, nil
	}
	if entering {
		r.writeString("<blockquote>")
	} else {
		r.writeString("</blockquote>\n")
	}
	return ast.WalkContinue, nil
}

var codeLanguages = map[string]string{
	"js": "javascript", "jsx": "javascript", "ts": "typescript", "tsx": "typescript",
	"sh": "bash", "shell": "bash", "zsh": "bash", "console": "bash",
	"yml": "yaml", "py": "python", "rb": "ruby", "md": "markdown",
	"golang": "go", "rs": "rust", "c++": "cpp", "cs": "csharp",
}

// plantumlFences are fenced-code languages rendered as PlantUML diagrams
// (the plantuml macro; requires a PlantUML app on the Confluence side).
var plantumlFences = map[string]bool{
	"plantuml": true, "puml": true, "uml": true,
}

func (r *sfRenderer) renderCodeBlock(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkSkipChildren, nil
	}
	var lang string
	if fenced, ok := node.(*ast.FencedCodeBlock); ok {
		if info := fenced.Language(source); info != nil {
			raw := strings.ToLower(strings.TrimSpace(string(info)))
			lang = codeLanguages[raw]
			if lang == "" {
				lang = raw
			}
		}
	}
	var code bytes.Buffer
	lines := node.Lines()
	for i := 0; i < lines.Len(); i++ {
		seg := lines.At(i)
		code.Write(seg.Value(source))
	}
	if plantumlFences[lang] {
		r.printf(`<ac:structured-macro ac:name="plantuml" ac:schema-version="1"><ac:plain-text-body><![CDATA[%s]]></ac:plain-text-body></ac:structured-macro>`+"\n",
			cdata(code.String()))
		return ast.WalkSkipChildren, nil
	}
	r.printf(`<ac:structured-macro ac:name="code" ac:schema-version="1"><ac:parameter ac:name="language">%s</ac:parameter><ac:plain-text-body><![CDATA[%s]]></ac:plain-text-body></ac:structured-macro>`+"\n",
		xmlEscape(lang), cdata(code.String()))
	return ast.WalkSkipChildren, nil
}

var summaryFindRe = regexp.MustCompile(`(?s)<summary>(.*?)</summary>`)

// renderHTMLBlock handles the two canonical <details> forms and escapes
// everything else to visible text (a whitelist sanitizer may come later).
// The canonical form is a contiguous "<details>" [ "<summary>T</summary>" ]
// block; markdown between the open and close blocks is parsed normally
// by goldmark and lands inside the expand body.
func (r *sfRenderer) renderHTMLBlock(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkSkipChildren, nil
	}
	lines := node.Lines()
	var b strings.Builder
	for i := 0; i < lines.Len(); i++ {
		seg := lines.At(i)
		b.Write(seg.Value(source))
	}
	text := strings.TrimSpace(b.String())
	switch {
	case strings.HasPrefix(strings.ToLower(text), "<details>"):
		title := "Details"
		if m := summaryFindRe.FindStringSubmatch(text); m != nil {
			title = strings.TrimSpace(m[1])
		}
		r.printf(`<ac:structured-macro ac:name="expand" ac:schema-version="1"><ac:parameter ac:name="title">%s</ac:parameter><ac:rich-text-body>`+"\n",
			xmlEscape(title))
	case strings.HasPrefix(strings.ToLower(text), "</details>"):
		r.writeString("</ac:rich-text-body></ac:structured-macro>\n")
	default:
		r.printf("<p>%s</p>\n", xmlEscape(text))
	}
	return ast.WalkSkipChildren, nil
}

// taskState reports whether the list item starts with a checkbox and
// whether that checkbox is checked.
func taskState(item ast.Node) (isTask, checked bool) {
	first := item.FirstChild()
	if first == nil {
		return false, false
	}
	cb := first.FirstChild()
	if cb == nil || cb.Kind() != east.KindTaskCheckBox {
		return false, false
	}
	return true, cb.(*east.TaskCheckBox).IsChecked
}

func (r *sfRenderer) renderList(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	n := node.(*ast.List)
	anyTask := false
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		if t, _ := taskState(c); t {
			anyTask = true
			break
		}
	}
	if anyTask {
		// Confluence task list; non-task items become unchecked tasks.
		if entering {
			r.writeString("<ac:task-list>")
		} else {
			r.writeString("</ac:task-list>\n")
		}
		return ast.WalkContinue, nil
	}
	if entering {
		if n.IsOrdered() {
			if n.Start > 1 {
				r.printf(`<ol start="%d">`, n.Start)
			} else {
				r.writeString("<ol>")
			}
		} else {
			r.writeString("<ul>")
		}
	} else {
		if n.IsOrdered() {
			r.writeString("</ol>\n")
		} else {
			r.writeString("</ul>\n")
		}
	}
	return ast.WalkContinue, nil
}

func (r *sfRenderer) renderListItem(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	isTask, checked := taskState(node)
	if isTask {
		if entering {
			r.taskID++
			status := "incomplete"
			if checked {
				status = "complete"
			}
			r.printf(`<ac:task><ac:task-id>%d</ac:task-id><ac:task-status>%s</ac:task-status><ac:task-body>`, r.taskID, status)
		} else {
			r.writeString("</ac:task-body></ac:task>")
		}
		return ast.WalkContinue, nil
	}
	if entering {
		r.writeString("<li>")
	} else {
		r.writeString("</li>\n")
	}
	return ast.WalkContinue, nil
}

func (r *sfRenderer) renderTaskCheckBox(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	return ast.WalkSkipChildren, nil // rendered at the item level
}

// ---------------------------------------------------------------------------
// tables

func (r *sfRenderer) renderTable(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if entering {
		r.writeString("<table><tbody>")
	} else {
		r.writeString("</tbody></table>\n")
	}
	return ast.WalkContinue, nil
}

func (r *sfRenderer) renderTableRow(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if entering {
		r.writeString("<tr>")
	} else {
		r.writeString("</tr>\n")
	}
	return ast.WalkContinue, nil
}

func (r *sfRenderer) renderTableCell(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	n := node.(*east.TableCell)
	tag, align := "td", ""
	if n.Parent() != nil && n.Parent().Kind() == east.KindTableHeader {
		tag = "th"
	}
	switch n.Alignment {
	case east.AlignLeft:
		align = ` style="text-align: left;"`
	case east.AlignCenter:
		align = ` style="text-align: center;"`
	case east.AlignRight:
		align = ` style="text-align: right;"`
	}
	if entering {
		r.printf("<%s%s>", tag, align)
	} else {
		r.printf("</%s>", tag)
	}
	return ast.WalkContinue, nil
}

// ---------------------------------------------------------------------------
// inlines

func (r *sfRenderer) renderText(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkContinue, nil
	}
	n := node.(*ast.Text)
	if r.alertSkipUntil >= 0 {
		// the "[!NOTE]" marker line is consumed by the alert macro;
		// inline parsing may split it into several text nodes
		if int(n.Segment.Start) < r.alertSkipUntil {
			return ast.WalkSkipChildren, nil
		}
		r.alertSkipUntil = -1
	}
	segment := n.Segment
	r.writeString(xmlEscape(string(segment.Value(source))))
	if n.SoftLineBreak() {
		r.writeString("\n")
	} else if n.HardLineBreak() {
		r.writeString("<br/>\n")
	}
	return ast.WalkContinue, nil
}

func (r *sfRenderer) renderCodeSpan(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if entering {
		r.writeString("<code>")
	} else {
		r.writeString("</code>")
	}
	return ast.WalkContinue, nil
}

func (r *sfRenderer) renderEmphasis(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	n := node.(*ast.Emphasis)
	tag := "em"
	if n.Level >= 2 {
		tag = "strong"
	}
	if entering {
		r.printf("<%s>", tag)
	} else {
		r.printf("</%s>", tag)
	}
	return ast.WalkContinue, nil
}

func (r *sfRenderer) renderStrikethrough(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if entering {
		r.writeString("<del>")
	} else {
		r.writeString("</del>")
	}
	return ast.WalkContinue, nil
}

func (r *sfRenderer) renderRawHTML(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkContinue, nil
	}
	n := node.(*ast.RawHTML)
	var b strings.Builder
	for i := 0; i < n.Segments.Len(); i++ {
		seg := n.Segments.At(i)
		b.Write(seg.Value(source))
	}
	r.writeString(xmlEscape(b.String()))
	return ast.WalkContinue, nil
}

func (r *sfRenderer) renderAutoLink(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	n := node.(*ast.AutoLink)
	if entering {
		url := string(n.URL(source))
		if n.AutoLinkType == ast.AutoLinkEmail && !strings.HasPrefix(url, "mailto:") {
			url = "mailto:" + url
		}
		r.printf(`<a href="%s">`, xmlEscape(url))
	} else {
		r.writeString("</a>")
	}
	return ast.WalkContinue, nil
}

// resolveLinkTarget classifies a link destination.
type linkKind int

const (
	linkExternal linkKind = iota
	linkPage
	linkAttachment
	linkDropped
)

// linkInfo is the classification of one open link node.
type linkInfo struct {
	kind      linkKind
	pageTitle string
	attName   string
	url       string
}

func hasScheme(s string) bool {
	for _, p := range []string{"http://", "https://", "mailto:", "ftp://", "tel:"} {
		if strings.HasPrefix(strings.ToLower(s), p) {
			return true
		}
	}
	return false
}

// cleanTarget normalizes a relative destination to a docs-root relpath.
func (r *sfRenderer) cleanTarget(dest string) string {
	dest = strings.ReplaceAll(dest, "\\", "/")
	dest = strings.TrimPrefix(dest, "./")
	dir := path.Dir(r.opts.FileRel)
	if r.opts.FileRel == "" {
		dir = "."
	}
	if dest == "" {
		return ""
	}
	return path.Clean(path.Join(dir, dest))
}

func (r *sfRenderer) classifyLink(dest []byte, context string) linkInfo {
	s := string(dest)
	if hasScheme(s) {
		return linkInfo{kind: linkExternal, url: s}
	}
	if strings.HasPrefix(s, "#") {
		r.opts.warnf("%s: anchor %q is dropped (Confluence anchors differ)", context, s)
		return linkInfo{kind: linkDropped}
	}
	p := s
	if i := strings.IndexAny(p, "#?"); i >= 0 {
		if p[i] == '#' {
			r.opts.warnf("%s: anchor part of %q is dropped", context, s)
		}
		p = p[:i]
	}
	if p == "" {
		return linkInfo{kind: linkDropped}
	}
	target := r.cleanTarget(p)
	if r.opts.LinkTitle != nil {
		if title, ok := r.opts.LinkTitle(target); ok {
			return linkInfo{kind: linkPage, pageTitle: title}
		}
		// a link to "dir" may point at dir/README.md or dir/index.md
		for _, idx := range []string{"README.md", "index.md"} {
			if title, ok := r.opts.LinkTitle(target + "/" + idx); ok {
				return linkInfo{kind: linkPage, pageTitle: title}
			}
		}
	}
	if r.opts.ResolveAttachment != nil {
		if name, _, _, ok := r.opts.ResolveAttachment(p); ok {
			return linkInfo{kind: linkAttachment, attName: name}
		}
	}
	r.opts.warnf("%s: unresolved target %q", context, s)
	return linkInfo{kind: linkDropped}
}

func (r *sfRenderer) renderLink(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	n := node.(*ast.Link)
	if entering {
		info := r.classifyLink(n.Destination, r.opts.FileRel)
		r.links = append(r.links, info)
		switch info.kind {
		case linkDropped:
			// keep the body text, no link
		case linkExternal:
			r.printf(`<a href="%s">`, xmlEscape(info.url))
		default:
			r.pushCapture() // body goes into CDATA
		}
		return ast.WalkContinue, nil
	}
	info := r.links[len(r.links)-1]
	r.links = r.links[:len(r.links)-1]
	switch info.kind {
	case linkDropped:
	case linkExternal:
		r.writeString("</a>")
	default:
		body := r.popCapture()
		if info.kind == linkPage {
			r.printf(`<ac:link><ri:page ri:content-title="%s"/><ac:plain-text-link-body><![CDATA[%s]]></ac:plain-text-link-body></ac:link>`,
				xmlEscape(info.pageTitle), cdata(body))
		} else {
			r.printf(`<ac:link><ri:attachment ri:filename="%s"/><ac:plain-text-link-body><![CDATA[%s]]></ac:plain-text-link-body></ac:link>`,
				xmlEscape(info.attName), cdata(body))
		}
	}
	return ast.WalkContinue, nil
}

func (r *sfRenderer) renderImage(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	n := node.(*ast.Image)
	if !entering {
		return ast.WalkSkipChildren, nil
	}
	dest := string(n.Destination)
	if hasScheme(dest) {
		r.printf(`<ac:image><ri:url ri:value="%s"/></ac:image>`, xmlEscape(dest))
		return ast.WalkSkipChildren, nil
	}
	if r.opts.ResolveAttachment == nil {
		r.opts.warnf("%s: image %q not resolved (no resolver)", r.opts.FileRel, dest)
		return ast.WalkSkipChildren, nil
	}
	name, absPath, sha, ok := r.opts.ResolveAttachment(dest)
	if !ok {
		r.opts.warnf("%s: image %q not found on disk", r.opts.FileRel, dest)
		r.printf(`<ac:image ac:alt="%s"/>`, xmlEscape(dest))
		return ast.WalkSkipChildren, nil
	}
	if prev, dup := r.nameBySha[sha]; dup {
		// same content under another name: reuse the first attachment
		if prev != name {
			r.opts.warnf("%s: %s and %s have identical content; using one attachment", r.opts.FileRel, prev, name)
		}
		name = prev
	} else {
		r.shaByName[name] = sha
		r.nameBySha[sha] = name
		r.attachments = append(r.attachments, Attachment{Name: name, Source: absPath, SHA256: sha})
	}
	alt := strings.TrimSpace(string(n.Text(source)))
	if alt != "" {
		r.printf(`<ac:image ac:alt="%s"><ri:attachment ri:filename="%s"/></ac:image>`, xmlEscape(alt), xmlEscape(name))
	} else {
		r.printf(`<ac:image><ri:attachment ri:filename="%s"/></ac:image>`, xmlEscape(name))
	}
	return ast.WalkSkipChildren, nil
}

// ensure the writer parameter is used (interface conformance readability)
var _ io.Writer = (*bytes.Buffer)(nil)
