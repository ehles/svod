package mapping_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ehles/svod/internal/mapping"
	"github.com/ehles/svod/internal/parse"
	"github.com/ehles/svod/internal/walk"
)

func buildTree(t *testing.T, files map[string]string) *walk.Node {
	t.Helper()
	root := t.TempDir()
	for rel, content := range files {
		abs := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(abs, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	n, err := walk.Walk(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	docs := map[string]*parse.Doc{}
	for rel, content := range files {
		doc, err := parse.Parse([]byte(content))
		if err != nil {
			t.Fatalf("parse %s: %v", rel, err)
		}
		docs[rel] = doc
	}
	return n
}

func mapTree(t *testing.T, files map[string]string) (*mapping.Page, error) {
	n := buildTree(t, files)
	docs := map[string]*parse.Doc{}
	for rel, content := range files {
		doc, _ := parse.Parse([]byte(content))
		docs[rel] = doc
	}
	return mapping.Build(n, docs, "Docs")
}

type flatPage struct {
	rel, title string
	children   int
}

func flatten(p *mapping.Page) []flatPage {
	var out []flatPage
	for _, x := range p.Flat() {
		out = append(out, flatPage{x.RelPath, x.Title, len(x.Children)})
	}
	return out
}

func TestIndexMapping(t *testing.T) {
	root, err := mapTree(t, map[string]string{
		"index.md":         "# Root Page\n\nroot",
		"guide/README.md":  "# Guide\n\nintro",
		"guide/install.md": "## Install\n\nhow",
		"guide/01-faq.md":  "# FAQ\n\nq/a",
		"api/v1.md":        "# V1 API\n\nspec",
	})
	if err != nil {
		t.Fatal(err)
	}
	got := flatten(root)
	want := []flatPage{
		{".", "Root Page", 2},
		{"api", "API", 1},
		{"api/v1.md", "V1 API", 0},
		{"guide", "Guide", 2},
		{"guide/01-faq.md", "FAQ", 0},
		{"guide/install.md", "Install", 0},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d pages, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("page %d: got {%s %q %d}, want {%s %q %d}",
				i, got[i].rel, got[i].title, got[i].children,
				want[i].rel, want[i].title, want[i].children)
		}
	}
}

func TestTitleFallbacks(t *testing.T) {
	root, err := mapTree(t, map[string]string{
		"explicit.md":     "---\ntitle: From FM\n---\n# Nope\n",
		"from-h1.md":      "# H1 Title\n",
		"07-name_file.md": "body only\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	titles := map[string]string{}
	for _, p := range root.Flat() {
		titles[p.RelPath] = p.Title
	}
	for rel, want := range map[string]string{
		"explicit.md":     "From FM",
		"from-h1.md":      "H1 Title",
		"07-name_file.md": "Name File",
	} {
		if titles[rel] != want {
			t.Errorf("%s: got %q, want %q", rel, titles[rel], want)
		}
	}
}

func TestFileDirConflict(t *testing.T) {
	_, err := mapTree(t, map[string]string{
		"index.md":   "# Root\n",
		"guide.md":   "# Guide file\n",
		"guide/x.md": "# X\n",
	})
	if err == nil {
		t.Fatal("expected conflict error for guide.md next to guide/")
	}
	want := "guide.md and the directory guide/"
	if !contains(err.Error(), want) {
		t.Errorf("error should mention %q, got: %v", want, err)
	}
}

func TestReadmeWinsOverIndex(t *testing.T) {
	root, err := mapTree(t, map[string]string{
		"README.md": "# From Readme\n",
		"index.md":  "# From Index\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	if root.Title != "From Readme" {
		t.Errorf("README.md should back the dir page, got title %q", root.Title)
	}
}

func TestWeightOrdersChildren(t *testing.T) {
	root, err := mapTree(t, map[string]string{
		"index.md":     "# Root\n",
		"zz-pinned.md": "---\nweight: 1\n---\npinned",
		"a-first.md":   "first",
	})
	if err != nil {
		t.Fatal(err)
	}
	order := []string{}
	for _, c := range root.Children {
		order = append(order, c.RelPath)
	}
	if len(order) != 2 || order[0] != "zz-pinned.md" {
		t.Errorf("weighted page should come first, got %v", order)
	}
}

func TestNaturalLess(t *testing.T) {
	cases := []struct{ a, b string }{
		{"a2", "a10"},
		{"01-x", "02-x"},
		{"v1.9", "v1.10"},
		{"a", "b"},
		{"api", "guide"},
	}
	for _, c := range cases {
		if !mapping.NaturalLess(c.a, c.b) {
			t.Errorf("NaturalLess(%q, %q) = false, want true", c.a, c.b)
		}
		if mapping.NaturalLess(c.b, c.a) {
			t.Errorf("NaturalLess(%q, %q) = true, want false", c.b, c.a)
		}
	}
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (func() bool {
		for i := 0; i+len(sub) <= len(s); i++ {
			if s[i:i+len(sub)] == sub {
				return true
			}
		}
		return false
	})()
}
