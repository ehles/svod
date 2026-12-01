package server_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ehles/svod/internal/app"
	"github.com/ehles/svod/internal/server"
)

const tinyPNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="

// fixture builds a docs tree + config and returns the server and config path.
func fixture(t *testing.T, confluenceURL, token string) (*server.Server, string) {
	t.Helper()
	tmp := t.TempDir()
	docs := filepath.Join(tmp, "docs")
	write(t, docs, "index.md", "# Root\n\n![pic](pic.png)\n")
	write(t, docs, "pic.png", "")
	cfgFile := filepath.Join(tmp, "svod.yaml")
	cfg := "url: " + confluenceURL + "\nspace: TST\nroot_page: 0\ndocs_dir: docs\n"
	if err := os.WriteFile(cfgFile, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	return server.New(server.Deps{
		AppOpts: app.Options{ConfigPath: cfgFile},
		Token:   token,
		Version: "test",
	}), cfgFile
}

func write(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if name == "pic.png" {
		os.WriteFile(filepath.Join(dir, name), []byte(tinyPNG), 0o644) //nolint:errcheck
		return
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestPlanAndPageEndpoints(t *testing.T) {
	srv, _ := fixture(t, "https://confluence.example.com", "tok")
	h := srv.Handler()

	res := httptest.NewRecorder()
	h.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/api/plan", nil))
	if res.Code != http.StatusOK {
		t.Fatalf("plan: %d %s", res.Code, res.Body)
	}
	var plan struct {
		Target string               `json:"target"`
		Counts struct{ Create int } `json:"counts"`
		Tree   struct {
			Title string `json:"title"`
			Kind  string `json:"kind"`
		} `json:"tree"`
		Warnings []string `json:"warnings"`
	}
	json.NewDecoder(res.Body).Decode(&plan) //nolint:errcheck
	if !strings.Contains(plan.Target, "TST") {
		t.Errorf("target: %q", plan.Target)
	}
	if plan.Tree.Title != "Root" || plan.Tree.Kind != "create" || plan.Counts.Create != 1 {
		t.Errorf("tree: %+v counts: %+v", plan.Tree, plan.Counts)
	}

	res = httptest.NewRecorder()
	h.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/api/page?rel=.", nil))
	if res.Code != http.StatusOK {
		t.Fatalf("page: %d", res.Code)
	}
	var page struct {
		Title       string              `json:"title"`
		Markdown    string              `json:"markdown"`
		Storage     string              `json:"storage"`
		Attachments []map[string]string `json:"attachments"`
	}
	json.NewDecoder(res.Body).Decode(&page) //nolint:errcheck
	if page.Title != "Root" || !strings.Contains(page.Storage, "ac:image") {
		t.Errorf("page: %+v", page)
	}
	if len(page.Attachments) != 1 || page.Attachments[0]["name"] != "pic.png" {
		t.Errorf("attachments: %+v", page.Attachments)
	}

	// attachment serving
	res = httptest.NewRecorder()
	h.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/api/attachment?rel=.&name=pic.png", nil))
	if res.Code != http.StatusOK {
		t.Errorf("attachment: %d", res.Code)
	}
}

func TestPushRequiresToken(t *testing.T) {
	srvNoTok, _ := fixture(t, "https://confluence.example.com", "")
	res := httptest.NewRecorder()
	srvNoTok.Handler().ServeHTTP(res, httptest.NewRequest(http.MethodPost, "/api/push", strings.NewReader("{}")))
	if res.Code != http.StatusBadRequest {
		t.Fatalf("push without token: %d", res.Code)
	}
}

// fakeConfluence answers the minimum REST surface for a create-only push.
func fakeConfluence(t *testing.T) *httptest.Server {
	t.Helper()
	n := 0
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/content":
			n++
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]any{"id": itoa(n), "title": "", "version": map[string]int{"number": 1}}) //nolint:errcheck
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/child/attachment"):
			w.WriteHeader(http.StatusOK)
			json.NewEncoder(w).Encode(map[string]any{"results": []any{}}) //nolint:errcheck
		default:
			t.Errorf("unexpected call %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
}

func itoa(n int) string { return string(rune('0' + n)) }

func TestPushFlowEndToEnd(t *testing.T) {
	conf := fakeConfluence(t)
	defer conf.Close()
	srv, cfgFile := fixture(t, conf.URL, "tok")
	h := srv.Handler()

	res := httptest.NewRecorder()
	h.ServeHTTP(res, httptest.NewRequest(http.MethodPost, "/api/push", strings.NewReader(`{"adopt":false}`)))
	if res.Code != http.StatusAccepted {
		t.Fatalf("push: %d %s", res.Code, res.Body.String())
	}

	// wait for the background push to write the state file
	statePath := filepath.Join(filepath.Dir(cfgFile), "svod.state.json")
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if raw, err := os.ReadFile(statePath); err == nil && strings.Contains(string(raw), `"pageId"`) {
			return // state written: push completed
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("push did not write state in time")
}
