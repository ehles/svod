// Package client is a minimal Confluence Data Center REST v1 client:
// PAT bearer auth, storage format pages, attachments, retries.
package client

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Options configures a Client.
type Options struct {
	BaseURL  string // e.g. https://confluence.example.com
	Token    string // PAT, sent as Authorization: Bearer
	CAFile   string // extra PEM bundle for corporate CAs
	Insecure bool   // skip TLS verification (stands only)
	Timeout  time.Duration
	MaxRetry int // attempts for retryable statuses, default 5
}

// Client talks to Confluence REST v1.
type Client struct {
	base     *url.URL
	http     *http.Client
	token    string
	maxRetry int
}

// New builds a Client; BaseURL and Token are required.
func New(opts Options) (*Client, error) {
	base, err := url.Parse(strings.TrimRight(opts.BaseURL, "/"))
	if err != nil {
		return nil, fmt.Errorf("bad url: %w", err)
	}
	tlsCfg := &tls.Config{InsecureSkipVerify: opts.Insecure} //nolint:gosec // opt-in flag
	if opts.CAFile != "" && !opts.Insecure {
		pool, err := loadCertPool(opts.CAFile)
		if err != nil {
			return nil, err
		}
		tlsCfg.RootCAs = pool
	}
	timeout := opts.Timeout
	if timeout == 0 {
		timeout = 60 * time.Second
	}
	retry := opts.MaxRetry
	if retry == 0 {
		retry = 5
	}
	return &Client{
		base: base,
		http: &http.Client{
			Timeout:   timeout,
			Transport: &http.Transport{TLSClientConfig: tlsCfg},
		},
		token:    opts.Token,
		maxRetry: retry,
	}, nil
}

func loadCertPool(path string) (*x509.CertPool, error) {
	path = expandHome(path)
	pem, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("ca_file: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("ca_file: no certificates parsed from %s", path)
	}
	return pool, nil
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, err := os.UserHomeDir()
		if err == nil {
			return filepath.Join(home, strings.TrimPrefix(p, "~"))
		}
	}
	return p
}

// Page is the subset of a Confluence page svod cares about.
type Page struct {
	ID        string      `json:"id"`
	Title     string      `json:"title"`
	Version   PageVersion `json:"version"`
	Ancestors []Ancestor  `json:"ancestors,omitempty"`
	Body      *PageBody   `json:"body,omitempty"`
}

// PageBody carries the storage-format body.
type PageBody struct {
	Storage struct {
		Value          string `json:"value"`
		Representation string `json:"representation"`
	} `json:"storage"`
}

// PageVersion is the mutable-version block of a page.
type PageVersion struct {
	Number int `json:"number"`
}

// Ancestor is a parent page reference.
type Ancestor struct {
	ID string `json:"id"`
}

// DirectParentID returns the closest ancestor id ("" at space root).
func (p *Page) DirectParentID() string {
	if len(p.Ancestors) == 0 {
		return ""
	}
	return p.Ancestors[len(p.Ancestors)-1].ID
}

// GetPage fetches a page with its current version.
func (c *Client) GetPage(ctx context.Context, id string) (*Page, error) {
	var page Page
	err := c.do(ctx, http.MethodGet, "/rest/api/content/"+url.PathEscape(id), "expand=version", nil, &page)
	if err != nil {
		return nil, err
	}
	return &page, nil
}

// GetPageWithBody fetches a page including its storage-format body.
func (c *Client) GetPageWithBody(ctx context.Context, id string) (*Page, error) {
	var page Page
	err := c.do(ctx, http.MethodGet, "/rest/api/content/"+url.PathEscape(id), "expand=version,body.storage", nil, &page)
	if err != nil {
		return nil, err
	}
	return &page, nil
}

// ChildPages returns the direct child pages of a page (paginated).
func (c *Client) ChildPages(ctx context.Context, id string) ([]Page, error) {
	var out []Page
	start := 0
	for {
		var res struct {
			Results []Page `json:"results"`
			Size    int    `json:"size"`
		}
		q := fmt.Sprintf("expand=version,body.storage&limit=50&start=%d", start)
		path := "/rest/api/content/" + url.PathEscape(id) + "/child/page"
		if err := c.do(ctx, http.MethodGet, path, q, nil, &res); err != nil {
			return nil, fmt.Errorf("children of %s: %w", id, err)
		}
		out = append(out, res.Results...)
		if len(res.Results) < 50 {
			return out, nil
		}
		start += len(res.Results)
	}
}

// AttachmentRef is a page attachment with its download path.
type AttachmentRef struct {
	Title     string `json:"title"`
	MediaType string `json:"mediaType"`
	Links     struct {
		Download string `json:"download"`
	} `json:"_links"`
}

// Attachments lists the attachments of a page (paginated).
func (c *Client) Attachments(ctx context.Context, id string) ([]AttachmentRef, error) {
	var out []AttachmentRef
	start := 0
	for {
		var res struct {
			Results []AttachmentRef `json:"results"`
		}
		q := fmt.Sprintf("limit=50&start=%d", start)
		path := "/rest/api/content/" + url.PathEscape(id) + "/child/attachment"
		if err := c.do(ctx, http.MethodGet, path, q, nil, &res); err != nil {
			return nil, fmt.Errorf("attachments of %s: %w", id, err)
		}
		out = append(out, res.Results...)
		if len(res.Results) < 50 {
			return out, nil
		}
		start += len(res.Results)
	}
}

// Download fetches a raw file by its API-relative path (attachment
// _links.download).
func (c *Client) Download(ctx context.Context, apiPath string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base.String()+apiPath, nil)
	if err != nil {
		return nil, err
	}
	c.auth(req)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("download %s: %s", apiPath, resp.Status)
	}
	return io.ReadAll(resp.Body)
}

type contentBody struct {
	Storage struct {
		Value          string `json:"value"`
		Representation string `json:"representation"`
	} `json:"storage"`
}

// CreatePage creates a page under parentID ("" = space root) and returns it.
func (c *Client) CreatePage(ctx context.Context, spaceKey, parentID, title, storage, message string) (*Page, error) {
	payload := map[string]any{
		"type":  "page",
		"title": title,
		"space": map[string]string{"key": spaceKey},
		"body":  contentBodyFactory(storage),
		"version": map[string]any{
			"number":  1,
			"message": message,
		},
	}
	if parentID != "" {
		payload["ancestors"] = []map[string]string{{"id": parentID}}
	}
	var page Page
	if err := c.do(ctx, http.MethodPost, "/rest/api/content", "", payload, &page); err != nil {
		return nil, fmt.Errorf("create %q: %w", title, err)
	}
	return &page, nil
}

func contentBodyFactory(storage string) map[string]any {
	return map[string]any{
		"storage": map[string]string{
			"value":          storage,
			"representation": "storage",
		},
	}
}

// UpdatePage replaces title/body of an existing page and optionally
// moves it under parentID ("" keeps the current parent). The version
// number is bumped server-side; the current one is fetched first.
func (c *Client) UpdatePage(ctx context.Context, pageID, spaceKey, parentID, title, storage, message string) (*Page, error) {
	cur, err := c.GetPage(ctx, pageID)
	if err != nil {
		return nil, fmt.Errorf("fetch %s: %w", pageID, err)
	}
	payload := map[string]any{
		"type":  "page",
		"title": title,
		"body":  contentBodyFactory(storage),
		"version": map[string]any{
			"number":  cur.Version.Number + 1,
			"message": message,
		},
	}
	if spaceKey != "" {
		payload["space"] = map[string]string{"key": spaceKey}
	}
	if parentID != "" {
		payload["ancestors"] = []map[string]string{{"id": parentID}}
	}
	var page Page
	if err := c.do(ctx, http.MethodPut, "/rest/api/content/"+url.PathEscape(pageID), "", payload, &page); err != nil {
		return nil, fmt.Errorf("update %s (%q): %w", pageID, title, err)
	}
	return &page, nil
}

// FindByTitle returns pages with an exact title in a space, including
// their direct parent, for --adopt.
func (c *Client) FindByTitle(ctx context.Context, spaceKey, title string) ([]Page, error) {
	q := url.Values{}
	q.Set("title", title)
	q.Set("spaceKey", spaceKey)
	q.Set("type", "page")
	q.Set("expand", "ancestors,version")
	var res struct {
		Results []Page `json:"results"`
	}
	if err := c.do(ctx, http.MethodGet, "/rest/api/content", q.Encode(), nil, &res); err != nil {
		return nil, fmt.Errorf("search title %q: %w", title, err)
	}
	return res.Results, nil
}

// TrashPage moves a page to the trash (recoverable).
func (c *Client) TrashPage(ctx context.Context, pageID string) error {
	if err := c.do(ctx, http.MethodDelete, "/rest/api/content/"+url.PathEscape(pageID), "", nil, nil); err != nil {
		return fmt.Errorf("trash %s: %w", pageID, err)
	}
	return nil
}

// PurgePage permanently deletes a trashed page.
func (c *Client) PurgePage(ctx context.Context, pageID string) error {
	err := c.do(ctx, http.MethodDelete, "/rest/api/content/"+url.PathEscape(pageID), "status=trashed", nil, nil)
	if err != nil {
		return fmt.Errorf("purge %s: %w", pageID, err)
	}
	return nil
}

// ArchivePages archives pages without deleting them (Confluence 7.10+).
func (c *Client) ArchivePages(ctx context.Context, pageIDs []string) error {
	payload := map[string]any{"pageIds": pageIDs}
	if err := c.do(ctx, http.MethodPost, "/rest/api/content/archive", "", payload, nil); err != nil {
		return fmt.Errorf("archive %v: %w", pageIDs, err)
	}
	return nil
}

// PageLabels returns the global label names of a page.
func (c *Client) PageLabels(ctx context.Context, pageID string) ([]string, error) {
	var res struct {
		Results []struct {
			Prefix string `json:"prefix"`
			Name   string `json:"name"`
		} `json:"results"`
	}
	path := "/rest/api/content/" + url.PathEscape(pageID) + "/label"
	if err := c.do(ctx, http.MethodGet, path, "", nil, &res); err != nil {
		return nil, fmt.Errorf("labels of %s: %w", pageID, err)
	}
	var names []string
	for _, l := range res.Results {
		if l.Prefix == "global" {
			names = append(names, l.Name)
		}
	}
	return names, nil
}

// AddLabels attaches global labels to a page.
func (c *Client) AddLabels(ctx context.Context, pageID string, names []string) error {
	if len(names) == 0 {
		return nil
	}
	payload := make([]map[string]string, 0, len(names))
	for _, n := range names {
		payload = append(payload, map[string]string{"prefix": "global", "name": n})
	}
	path := "/rest/api/content/" + url.PathEscape(pageID) + "/label"
	if err := c.do(ctx, http.MethodPost, path, "", payload, nil); err != nil {
		return fmt.Errorf("add labels %v to %s: %w", names, pageID, err)
	}
	return nil
}

// DeleteLabel removes one label from a page.
func (c *Client) DeleteLabel(ctx context.Context, pageID, name string) error {
	path := "/rest/api/content/" + url.PathEscape(pageID) + "/label"
	q := "name=" + url.QueryEscape(name)
	if err := c.do(ctx, http.MethodDelete, path, q, nil, nil); err != nil {
		return fmt.Errorf("delete label %q from %s: %w", name, pageID, err)
	}
	return nil
}

// UploadAttachment uploads one file as an attachment of a page. Uploading
// an existing name creates a new attachment version.
func (c *Client) UploadAttachment(ctx context.Context, pageID, name string, content []byte) error {
	endpoint := "/rest/api/content/" + url.PathEscape(pageID) + "/child/attachment"
	u := c.base.JoinPath(endpoint)
	body := &bytes.Buffer{}
	mw := multipart.NewWriter(body)
	fw, err := mw.CreateFormFile("file", name)
	if err != nil {
		return err
	}
	if _, err := fw.Write(content); err != nil {
		return err
	}
	if err := mw.Close(); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), body)
	if err != nil {
		return err
	}
	c.auth(req)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("X-Atlassian-Token", "no-check")
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("upload attachment %q to %s: %s", name, pageID, c.errBody(resp))
	}
	io.Copy(io.Discard, resp.Body) //nolint:errcheck
	return nil
}

func (c *Client) auth(req *http.Request) {
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")
}

// do runs a JSON request with retries on 429/502/503/504 and network
// errors. query is a raw query string ("" for none); path must not
// contain "?" (JoinPath would escape it).
func (c *Client) do(ctx context.Context, method, path, query string, payload any, out any) error {
	var body []byte
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		body = b
	}
	u := c.base.JoinPath(path)
	u.RawQuery = query
	var lastErr error
	for attempt := 0; attempt <= c.maxRetry; attempt++ {
		if attempt > 0 {
			if err := sleepBackoff(ctx, attempt, lastErr); err != nil {
				return err
			}
		}
		var reader io.Reader
		if body != nil {
			reader = bytes.NewReader(body)
		}
		req, err := http.NewRequestWithContext(ctx, method, u.String(), reader)
		if err != nil {
			return err
		}
		c.auth(req)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if method != http.MethodGet && method != http.MethodHead {
			req.Header.Set("X-Atlassian-Token", "no-check")
		}
		resp, err := c.http.Do(req)
		if err != nil {
			lastErr = err // network error: retry
			continue
		}
		if retryable(resp.StatusCode) && attempt < c.maxRetry {
			secs := 0
			if v := resp.Header.Get("Retry-After"); v != "" {
				fmt.Sscanf(v, "%d", &secs)
			}
			lastErr = retryAfterError{seconds: secs, status: resp.StatusCode}
			resp.Body.Close()
			continue
		}
		defer resp.Body.Close()
		if resp.StatusCode/100 != 2 {
			return c.apiError(resp)
		}
		if out == nil {
			io.Copy(io.Discard, resp.Body) //nolint:errcheck
			return nil
		}
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return fmt.Errorf("giving up after %d attempts: %w", c.maxRetry+1, lastErr)
}

func retryable(status int) bool {
	return status == http.StatusTooManyRequests ||
		status == http.StatusBadGateway ||
		status == http.StatusServiceUnavailable ||
		status == http.StatusGatewayTimeout
}

func sleepBackoff(ctx context.Context, attempt int, cause error) error {
	d := time.Duration(500<<(attempt-1)) * time.Millisecond
	if d > 30*time.Second {
		d = 30 * time.Second
	}
	d += time.Duration(rand.Intn(100)) * time.Millisecond
	var ra retryAfterError
	if errors.As(cause, &ra) && ra.seconds > 0 {
		if d2 := time.Duration(ra.seconds) * time.Second; d2 > d {
			d = d2
		}
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

type retryAfterError struct {
	seconds int
	status  int
}

func (e retryAfterError) Error() string {
	if e.seconds > 0 {
		return fmt.Sprintf("status %d, retry-after %ds", e.status, e.seconds)
	}
	return fmt.Sprintf("status %d", e.status)
}

func (c *Client) errBody(resp *http.Response) string {
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
	return fmt.Sprintf("%s: %s", resp.Status, strings.TrimSpace(string(raw)))
}

func (c *Client) apiError(resp *http.Response) error {
	// structured Confluence error message when available
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
	var e struct {
		Message string `json:"message"`
	}
	msg := strings.TrimSpace(string(raw))
	if json.Unmarshal(raw, &e) == nil && e.Message != "" {
		msg = e.Message
	}
	return fmt.Errorf("%s: %s", resp.Status, msg)
}
