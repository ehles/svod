package dump_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ehles/svod/internal/client"
	"github.com/ehles/svod/internal/dump"
)

// fakeDump serves a fixed subtree with a subset of storage constructs.
type fakeDump struct{}

func (f *fakeDump) GetPageWithBody(ctx context.Context, id string) (*client.Page, error) {
	if id != "1" {
		return nil, os.ErrNotExist
	}
	return page(id, "Guide", `<h2>Install</h2><p>Do <strong>this</strong> and <code>that</code>.</p>`), nil
}

func (f *fakeDump) ChildPages(ctx context.Context, id string) ([]client.Page, error) {
	switch id {
	case "1":
		return []client.Page{*page("2", "Install", `<ac:structured-macro ac:name="code" ac:schema-version="1"><ac:parameter ac:name="language">bash</ac:parameter><ac:plain-text-body><![CDATA[go install x]]></ac:plain-text-body></ac:structured-macro><ac:task-list><ac:task><ac:task-id>1</ac:task-id><ac:task-status>complete</ac:task-status><ac:task-body>done</ac:task-body></ac:task></ac:task-list>`),
			*page("3", "FAQ", `<p>See <ac:link><ri:page ri:content-title="Install"/><ac:plain-text-link-body><![CDATA[install page]]></ac:plain-text-link-body></ac:link> and <ac:image><ri:attachment ri:filename="shot.png"/></ac:image></p>`)}, nil
	default:
		return nil, nil
	}
}

func (f *fakeDump) Attachments(ctx context.Context, id string) ([]client.AttachmentRef, error) {
	if id == "3" {
		ref := client.AttachmentRef{Title: "shot.png"}
		ref.Links.Download = "/download/shot.png"
		return []client.AttachmentRef{ref}, nil
	}
	return nil, nil
}

func (f *fakeDump) Download(ctx context.Context, apiPath string) ([]byte, error) {
	return []byte("PNGDATA"), nil
}

func page(id, title, storage string) *client.Page {
	p := &client.Page{ID: id, Title: title}
	p.Body = &client.PageBody{}
	p.Body.Storage.Value = storage
	return p
}

func TestDumpTree(t *testing.T) {
	dir := t.TempDir()
	err := dump.Run(context.Background(), &fakeDump{}, "1", dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	// tree layout: Guide (children) -> guide/README.md, leaves inside
	read := func(rel string) string {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(dir, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		return string(raw)
	}
	guide := read("guide/README.md")
	if !strings.Contains(guide, "# Guide") || !strings.Contains(guide, "## Install") {
		t.Errorf("guide README:\n%s", guide)
	}
	install := read("guide/install.md")
	if !strings.Contains(install, "```bash\ngo install x") || !strings.Contains(install, "- [x] done") {
		t.Errorf("install:\n%s", install)
	}
	faq := read("guide/faq.md")
	if !strings.Contains(faq, "[install page](install.md)") {
		t.Errorf("page link should resolve to sibling: \n%s", faq)
	}
	if !strings.Contains(faq, "![shot.png](shot.png)") {
		t.Errorf("image should reference local attachment:\n%s", faq)
	}
	att := read("guide/shot.png")
	if att != "PNGDATA" {
		t.Errorf("attachment content: %q", att)
	}
}

func TestConvertPanelsAndDetails(t *testing.T) {
	storage := `<ac:structured-macro ac:name="warning"><ac:rich-text-body><p>careful</p></ac:rich-text-body></ac:structured-macro>` +
		`<ac:structured-macro ac:name="expand"><ac:parameter ac:name="title">More</ac:parameter><ac:rich-text-body><p>hidden</p></ac:rich-text-body></ac:structured-macro>` +
		`<table><tbody><tr><th>a</th><th>b</th></tr><tr><td>1</td><td>2</td></tr></tbody></table>`
	md, err := dump.Convert(storage, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"> [!WARNING]", "> careful",
		"<details>", "<summary>More</summary>", "hidden", "</details>",
		"| a | b |", "| --- | --- |", "| 1 | 2 |",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("missing %q in:\n%s", want, md)
		}
	}
}
