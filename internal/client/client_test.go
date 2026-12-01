package client_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ehles/svod/internal/client"
)

func testClient(t *testing.T, handler http.HandlerFunc) (*client.Client, *[]string) {
	t.Helper()
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.RequestURI())
		if r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("missing bearer auth on %s", r.URL)
		}
		handler(w, r)
	}))
	t.Cleanup(srv.Close)
	c, err := client.New(client.Options{BaseURL: srv.URL, Token: "tok", MaxRetry: 1})
	if err != nil {
		t.Fatal(err)
	}
	return c, &calls
}

func writeJSON(t *testing.T, w http.ResponseWriter, v any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v) //nolint:errcheck
}

func TestUpdateMovesPage(t *testing.T) {
	var gotAncestors, gotVersion any
	c, calls := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/rest/api/content/7"):
			writeJSON(t, w, map[string]any{"id": "7", "title": "Old", "version": map[string]int{"number": 3}})
		case r.Method == http.MethodPut:
			var body map[string]any
			json.NewDecoder(r.Body).Decode(&body) //nolint:errcheck
			gotAncestors = body["ancestors"]
			gotVersion = body["version"]
			writeJSON(t, w, map[string]any{"id": "7", "title": "New", "version": map[string]int{"number": 4}})
		default:
			t.Errorf("unexpected call %s %s", r.Method, r.URL)
		}
	})
	page, err := c.UpdatePage(context.Background(), "7", "DOC", "9", "New", "<p>x</p>", "msg")
	if err != nil {
		t.Fatal(err)
	}
	if page.Version.Number != 4 {
		t.Errorf("version = %d", page.Version.Number)
	}
	if gotVersion.(map[string]any)["number"].(float64) != 4 {
		t.Errorf("PUT version should be current+1: %v", gotVersion)
	}
	anc, _ := gotAncestors.([]any)
	if len(anc) != 1 || anc[0].(map[string]any)["id"] != "9" {
		t.Errorf("PUT ancestors should carry new parent: %v", gotAncestors)
	}
	if len(*calls) != 2 || (*calls)[0] != "GET /rest/api/content/7?expand=version" {
		t.Errorf("calls: %v", *calls)
	}
}

func TestFindByTitle(t *testing.T) {
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("title") != "Guide" || r.URL.Query().Get("spaceKey") != "DOC" {
			t.Errorf("bad query: %s", r.URL.RawQuery)
		}
		writeJSON(t, w, map[string]any{"results": []map[string]any{
			{"id": "5", "title": "Guide", "ancestors": []map[string]string{{"id": "1"}}},
		}})
	})
	pages, err := c.FindByTitle(context.Background(), "DOC", "Guide")
	if err != nil {
		t.Fatal(err)
	}
	if len(pages) != 1 || pages[0].ID != "5" || pages[0].DirectParentID() != "1" {
		t.Errorf("pages: %+v", pages)
	}
}

func TestTrashPurge(t *testing.T) {
	purged := ""
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete {
			t.Errorf("expected DELETE, got %s", r.Method)
			return
		}
		if r.URL.Query().Get("status") == "trashed" {
			purged = r.URL.Path
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	if err := c.TrashPage(context.Background(), "42"); err != nil {
		t.Fatal(err)
	}
	if err := c.PurgePage(context.Background(), "42"); err != nil {
		t.Fatal(err)
	}
	if purged != "/rest/api/content/42" {
		t.Errorf("purge path: %s", purged)
	}
}

func TestArchivePages(t *testing.T) {
	var ids []string
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/rest/api/content/archive" || r.Method != http.MethodPost {
			t.Errorf("unexpected %s %s", r.Method, r.URL)
		}
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body) //nolint:errcheck
		for _, v := range body["pageIds"].([]any) {
			ids = append(ids, v.(string))
		}
		w.WriteHeader(http.StatusNoContent)
	})
	if err := c.ArchivePages(context.Background(), []string{"1", "2"}); err != nil {
		t.Fatal(err)
	}
	if len(ids) != 2 || ids[0] != "1" || ids[1] != "2" {
		t.Errorf("archived ids: %v", ids)
	}
}

func TestRetryOn429(t *testing.T) {
	n := 0
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		n++
		if n == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		writeJSON(t, w, map[string]any{"id": "1", "version": map[string]int{"number": 1}})
	})
	if _, err := c.GetPage(context.Background(), "1"); err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Errorf("expected retry, requests: %d", n)
	}
}

func TestErrorBodyReported(t *testing.T) {
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		io.WriteString(w, `{"message":"Duplicate page title"}`) //nolint:errcheck
	})
	_, err := c.GetPage(context.Background(), "1")
	if err == nil || !strings.Contains(err.Error(), "Duplicate page title") {
		t.Errorf("error should surface Confluence message: %v", err)
	}
}
