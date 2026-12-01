package render_test

import (
	"strings"
	"testing"

	"github.com/ehles/svod/internal/render"
)

func renderMD(t *testing.T, opts render.Options, src string) render.Result {
	t.Helper()
	opts.Warnings = &[]string{}
	res, err := render.Render(opts, []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestCoreMarkdown(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"heading+para", "## Hello\n\nworld", "<h2>Hello</h2>\n<p>world</p>\n"},
		{"emphasis", "**b** *i* `c` ~~s~~", "<p><strong>b</strong> <em>i</em> <code>c</code> <del>s</del></p>\n"},
		{"ul", "- a\n- b", "<ul><li>a</li>\n<li>b</li>\n</ul>\n"},
		{"ol start", "3. c\n4. d", `<ol start="3"><li>c</li>` + "\n" + `<li>d</li>` + "\n</ol>\n"},
		{"nested", "- a\n  - b", "<ul><li>a<ul><li>b</li>\n</ul>\n</li>\n</ul>\n"},
		{"quote", "> quoted", "<blockquote><p>quoted</p>\n</blockquote>\n"},
		{"hr", "---", "<hr/>\n"},
		{"xml escape", "a < b & c", "<p>a &lt; b &amp; c</p>\n"},
		{"link ext", "[x](https://a.io)", `<p><a href="https://a.io">x</a></p>` + "\n"},
		{"break", "a  \nb", "<p>a<br/>\nb</p>\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := renderMD(t, render.Options{PageTitle: "T", FileRel: "x.md"}, tc.in)
			if res.Storage != tc.want {
				t.Errorf("got:\n%s\nwant:\n%s", res.Storage, tc.want)
			}
		})
	}
}

func TestCodeMacro(t *testing.T) {
	res := renderMD(t, render.Options{FileRel: "x.md"}, "```go\nfmt.Println(1)\n```")
	want := `<ac:structured-macro ac:name="code" ac:schema-version="1"><ac:parameter ac:name="language">go</ac:parameter><ac:plain-text-body><![CDATA[fmt.Println(1)
]]></ac:plain-text-body></ac:structured-macro>` + "\n"
	if res.Storage != want {
		t.Errorf("got:\n%s\nwant:\n%s", res.Storage, want)
	}

	res = renderMD(t, render.Options{FileRel: "x.md"}, "```js\nx\n```")
	if !strings.Contains(res.Storage, `<ac:parameter ac:name="language">javascript</ac:parameter>`) {
		t.Errorf("js should map to javascript: %s", res.Storage)
	}
}

func TestTaskList(t *testing.T) {
	res := renderMD(t, render.Options{FileRel: "x.md"}, "- [ ] todo\n- [x] done")
	want := `<ac:task-list><ac:task><ac:task-id>1</ac:task-id><ac:task-status>incomplete</ac:task-status><ac:task-body>todo</ac:task-body></ac:task><ac:task><ac:task-id>2</ac:task-id><ac:task-status>complete</ac:task-status><ac:task-body>done</ac:task-body></ac:task></ac:task-list>` + "\n"
	if res.Storage != want {
		t.Errorf("got:\n%s\nwant:\n%s", res.Storage, want)
	}
}

func TestTable(t *testing.T) {
	res := renderMD(t, render.Options{FileRel: "x.md"}, "| a | b |\n|:-:|--:|\n| 1 | 2 |")
	want := `<table><tbody><tr><th style="text-align: center;">a</th><th style="text-align: right;">b</th></tr>` + "\n" +
		`<tr><td style="text-align: center;">1</td><td style="text-align: right;">2</td></tr>` + "\n" +
		`</tbody></table>` + "\n"
	if res.Storage != want {
		t.Errorf("got:\n%s\nwant:\n%s", res.Storage, want)
	}
}

func TestPageLinkAndAnchors(t *testing.T) {
	opts := render.Options{
		FileRel: "guide/install.md",
		LinkTitle: func(rel string) (string, bool) {
			if rel == "guide/faq.md" {
				return "FAQ", true
			}
			return "", false
		},
	}
	res := renderMD(t, opts, "[see faq](./faq.md)")
	want := `<p><ac:link><ri:page ri:content-title="FAQ"/><ac:plain-text-link-body><![CDATA[see faq]]></ac:plain-text-link-body></ac:link></p>` + "\n"
	if res.Storage != want {
		t.Errorf("got:\n%s\nwant:\n%s", res.Storage, want)
	}

	res = renderMD(t, opts, "[top](#top)")
	if strings.Contains(res.Storage, "ac:link") {
		t.Errorf("anchor link should not become ac:link: %s", res.Storage)
	}
	if res.Storage != "<p>top</p>\n" {
		t.Errorf("anchor link body should stay as text: %s", res.Storage)
	}
}

func TestImageAttachment(t *testing.T) {
	opts := render.Options{
		FileRel: "guide/install.md",
		ResolveAttachment: func(src string) (name, abs, sha string, ok bool) {
			return "shot.png", "/tmp/shot.png", "deadbeef", true
		},
	}
	res := renderMD(t, opts, "![alt text](img/shot.png)")
	want := `<p><ac:image ac:alt="alt text"><ri:attachment ri:filename="shot.png"/></ac:image></p>` + "\n"
	if res.Storage != want {
		t.Errorf("got:\n%s\nwant:\n%s", res.Storage, want)
	}
	if len(res.Attachments) != 1 || res.Attachments[0].SHA256 != "deadbeef" {
		t.Errorf("attachment not collected: %+v", res.Attachments)
	}
	// same content twice -> single attachment
	res = renderMD(t, opts, "![](a.png)![](b.png)")
	if len(res.Attachments) != 1 {
		t.Errorf("sha dedup failed: %+v", res.Attachments)
	}
}

func TestFirstH1DroppedWhenEqualsTitle(t *testing.T) {
	res := renderMD(t, render.Options{PageTitle: "Install", FileRel: "x.md"}, "# Install\n\nbody")
	want := "<p>body</p>\n"
	if res.Storage != want {
		t.Errorf("got %q, want %q", res.Storage, want)
	}
	// a different H1 stays
	res = renderMD(t, render.Options{PageTitle: "Other", FileRel: "x.md"}, "# Install\n\nbody")
	if !strings.Contains(res.Storage, "<h1>Install</h1>") {
		t.Errorf("unrelated H1 must stay: %q", res.Storage)
	}
}

func TestRawHtmlEscaped(t *testing.T) {
	res := renderMD(t, render.Options{FileRel: "x.md"}, "a <b>bold</b> c")
	if strings.Contains(res.Storage, "<b>") {
		t.Errorf("raw html must be escaped: %q", res.Storage)
	}
	if !strings.Contains(res.Storage, "&lt;b&gt;") {
		t.Errorf("raw html should stay visible as text: %q", res.Storage)
	}
}

func TestHashCoversVersion(t *testing.T) {
	h1 := render.Hash("T", "x", nil)
	if h1 == render.Hash("T2", "x", nil) || h1 == render.Hash("T", "y", nil) {
		t.Error("hash should cover title and storage")
	}
}

func TestPlantUMLMacro(t *testing.T) {
	for _, fence := range []string{"plantuml", "puml", "uml"} {
		src := "```" + fence + "\n@startuml\nAlice -> Bob: hi\n@enduml\n```"
		res := renderMD(t, render.Options{FileRel: "x.md"}, src)
		want := `<ac:structured-macro ac:name="plantuml" ac:schema-version="1"><ac:plain-text-body><![CDATA[@startuml` + "\n" +
			`Alice -> Bob: hi` + "\n" + `@enduml` + "\n" + `]]></ac:plain-text-body></ac:structured-macro>` + "\n"
		if res.Storage != want {
			t.Errorf("%s:\ngot:  %s\nwant: %s", fence, res.Storage, want)
		}
	}
	// non-diagram code still uses the code macro
	res := renderMD(t, render.Options{FileRel: "x.md"}, "```go\nx\n```")
	if !strings.Contains(res.Storage, `ac:name="code"`) {
		t.Errorf("go must stay a code macro: %s", res.Storage)
	}
}
