package parse_test

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/ehles/svod/internal/parse"
)

// Front-matter written for other tools (slide decks, static-site
// generators) carries keys svod does not know; they must not fail the
// parse, and only the leading block is stripped — "---" separators later
// in the body stay.
func TestUnknownFrontMatterKeysIgnored(t *testing.T) {
	src := "---\n" +
		"author: Jane Doe\n" +
		"date: 2026-12-01\n" +
		"title: Prechecks\n" +
		"paging: Slide %d / %d\n" +
		"labels: [demo]\n" +
		"weight: 3\n" +
		"toc: true\n" +
		"---\n" +
		"# Prechecks\n\n---\n\n## Problem\n"
	doc, err := parse.Parse([]byte(src))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if doc.Meta.Title != "Prechecks" || !doc.Meta.TOC ||
		!slices.Equal(doc.Meta.Labels, []string{"demo"}) ||
		doc.Meta.Weight == nil || *doc.Meta.Weight != 3 {
		t.Errorf("known keys lost: %+v", doc.Meta)
	}
	if got := slices.Sorted(maps.Keys(doc.Meta.Extra)); !slices.Equal(got, []string{"author", "date", "paging"}) {
		t.Errorf("unknown keys = %v, want [author date paging]", got)
	}
	if body := string(doc.Body); !strings.HasPrefix(body, "# Prechecks\n") || !strings.Contains(body, "\n---\n\n## Problem\n") {
		t.Errorf("body = %q, want the leading block stripped and later --- kept", body)
	}
	if doc.FirstH1 != "Prechecks" {
		t.Errorf("FirstH1 = %q, want Prechecks", doc.FirstH1)
	}
}

func TestNoUnknownFrontMatterKeys(t *testing.T) {
	for name, src := range map[string]string{
		"known keys only": "---\ntitle: T\nlabels: [a]\n---\nbody\n",
		"no front matter": "# T\n\nbody\n",
	} {
		doc, err := parse.Parse([]byte(src))
		if err != nil {
			t.Fatalf("%s: Parse: %v", name, err)
		}
		if len(doc.Meta.Extra) != 0 {
			t.Errorf("%s: Extra = %v, want none", name, doc.Meta.Extra)
		}
	}
}

// Strictness stays for the keys svod does know.
func TestBadFrontMatterValueIsError(t *testing.T) {
	for name, src := range map[string]string{
		"weight":    "---\nweight: abc\n---\n",
		"labels":    "---\nlabels: docs\n---\n",
		"duplicate": "---\ntitle: a\ntitle: b\n---\n",
	} {
		if _, err := parse.Parse([]byte(src)); err == nil || !strings.HasPrefix(err.Error(), "front-matter:") {
			t.Errorf("%s: err = %v, want a front-matter error", name, err)
		}
	}
}
