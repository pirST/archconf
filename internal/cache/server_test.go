package cache

import (
	"bytes"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newTestCache(t *testing.T) (*Handler, *httptest.Server, string) {
	t.Helper()
	dir := t.TempDir()
	handler, err := NewHandler(dir, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("NewHandler() error: %v", err)
	}
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return handler, srv, dir
}

func upload(t *testing.T, url string, body []byte, headers map[string]string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPut, url, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("PUT %s: %v", url, err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func TestServerPutHeadGetRoundTrip(t *testing.T) {
	_, srv, dir := newTestCache(t)
	body := []byte("package payload")
	resp := upload(t, srv.URL+"/jq-1.8.2-1-x86_64.pkg.tar.zst", body, map[string]string{
		HeaderOriginETag:         `"pkg-v1"`,
		HeaderOriginLastModified: "Wed, 27 Dec 2026 10:00:00 GMT",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("PUT status = %d, want 201", resp.StatusCode)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "jq-1.8.2-1-x86_64.pkg.tar.zst")); err != nil || !bytes.Equal(got, body) {
		t.Fatalf("stored file = %q, %v; want %q", got, err, body)
	}

	headReq, _ := http.NewRequest(http.MethodHead, srv.URL+"/jq-1.8.2-1-x86_64.pkg.tar.zst", nil)
	headResp, err := http.DefaultClient.Do(headReq)
	if err != nil {
		t.Fatalf("HEAD: %v", err)
	}
	defer headResp.Body.Close()
	if headResp.StatusCode != http.StatusOK {
		t.Fatalf("HEAD status = %d, want 200", headResp.StatusCode)
	}
	if headResp.Header.Get("ETag") != `"pkg-v1"` {
		t.Fatalf("HEAD ETag = %q", headResp.Header.Get("ETag"))
	}
	if headResp.Header.Get("Last-Modified") != "Wed, 27 Dec 2026 10:00:00 GMT" {
		t.Fatalf("HEAD Last-Modified = %q", headResp.Header.Get("Last-Modified"))
	}
	if headResp.ContentLength != int64(len(body)) {
		t.Fatalf("HEAD Content-Length = %d, want %d", headResp.ContentLength, len(body))
	}
	if headBody, _ := io.ReadAll(headResp.Body); len(headBody) != 0 {
		t.Fatalf("HEAD returned body: %q", headBody)
	}

	getResp, err := http.Get(srv.URL + "/jq-1.8.2-1-x86_64.pkg.tar.zst")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer getResp.Body.Close()
	if getResp.StatusCode != http.StatusOK {
		t.Fatalf("GET status = %d, want 200", getResp.StatusCode)
	}
	got, _ := io.ReadAll(getResp.Body)
	if !bytes.Equal(got, body) {
		t.Fatalf("GET body = %q, want %q", got, body)
	}
	if getResp.Header.Get("ETag") != `"pkg-v1"` {
		t.Fatalf("GET ETag = %q", getResp.Header.Get("ETag"))
	}
}

func TestServerOverwriteUpdatesMetadata(t *testing.T) {
	_, srv, _ := newTestCache(t)
	if resp := upload(t, srv.URL+"/extra.db", []byte("old"), map[string]string{
		HeaderOriginETag: `"v1"`,
	}); resp.StatusCode != http.StatusCreated {
		t.Fatalf("first PUT status = %d", resp.StatusCode)
	}
	if resp := upload(t, srv.URL+"/extra.db", []byte("new database"), map[string]string{
		HeaderOriginETag:         `"v2"`,
		HeaderOriginLastModified: "Thu, 28 Dec 2026 11:00:00 GMT",
	}); resp.StatusCode != http.StatusCreated {
		t.Fatalf("second PUT status = %d", resp.StatusCode)
	}
	getResp, err := http.Get(srv.URL + "/extra.db")
	if err != nil {
		t.Fatal(err)
	}
	defer getResp.Body.Close()
	got, _ := io.ReadAll(getResp.Body)
	if string(got) != "new database" {
		t.Fatalf("GET body = %q", got)
	}
	if getResp.Header.Get("ETag") != `"v2"` {
		t.Fatalf("ETag = %q, want v2", getResp.Header.Get("ETag"))
	}
	if getResp.Header.Get("Last-Modified") != "Thu, 28 Dec 2026 11:00:00 GMT" {
		t.Fatalf("Last-Modified = %q", getResp.Header.Get("Last-Modified"))
	}
}

func TestServerUploadWithoutValidators(t *testing.T) {
	_, srv, _ := newTestCache(t)
	if resp := upload(t, srv.URL+"/extra.db", []byte("db"), nil); resp.StatusCode != http.StatusCreated {
		t.Fatalf("PUT status = %d", resp.StatusCode)
	}
	headResp, err := http.Head(srv.URL + "/extra.db")
	if err != nil {
		t.Fatal(err)
	}
	defer headResp.Body.Close()
	if headResp.Header.Get("ETag") != "" || headResp.Header.Get("Last-Modified") != "" {
		t.Fatalf("unexpected validators: ETag=%q LM=%q", headResp.Header.Get("ETag"), headResp.Header.Get("Last-Modified"))
	}
}

func TestServerEpochFilename(t *testing.T) {
	_, srv, dir := newTestCache(t)
	key := "alsa-card-profiles-1:1.6.12-1-x86_64.pkg.tar.zst"
	body := []byte("epoch package")
	if resp := upload(t, srv.URL+"/"+key, body, map[string]string{
		HeaderOriginETag: `"epoch-v1"`,
	}); resp.StatusCode != http.StatusCreated {
		t.Fatalf("PUT status = %d, want 201", resp.StatusCode)
	}
	if got, err := os.ReadFile(filepath.Join(dir, key)); err != nil || !bytes.Equal(got, body) {
		t.Fatalf("stored file = %q, %v; want %q", got, err, body)
	}
	headResp, err := http.Head(srv.URL + "/" + key)
	if err != nil {
		t.Fatal(err)
	}
	headResp.Body.Close()
	if headResp.StatusCode != http.StatusOK || headResp.Header.Get("ETag") != `"epoch-v1"` {
		t.Fatalf("HEAD status=%d ETag=%q", headResp.StatusCode, headResp.Header.Get("ETag"))
	}
	getResp, err := http.Get(srv.URL + "/" + key)
	if err != nil {
		t.Fatal(err)
	}
	defer getResp.Body.Close()
	got, _ := io.ReadAll(getResp.Body)
	if getResp.StatusCode != http.StatusOK || !bytes.Equal(got, body) {
		t.Fatalf("GET status=%d body=%q", getResp.StatusCode, got)
	}
	listResp, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer listResp.Body.Close()
	listing, _ := io.ReadAll(listResp.Body)
	if !strings.Contains(string(listing), key) {
		t.Fatalf("listing missing epoch filename:\n%s", listing)
	}
}

func TestServerListingAndHealth(t *testing.T) {
	_, srv, dir := newTestCache(t)
	if resp := upload(t, srv.URL+"/jq-1.8.2-1-x86_64.pkg.tar.zst", []byte("pkg"), nil); resp.StatusCode != http.StatusCreated {
		t.Fatalf("PUT status = %d", resp.StatusCode)
	}
	if resp := upload(t, srv.URL+"/extra.db", []byte("db"), nil); resp.StatusCode != http.StatusCreated {
		t.Fatalf("PUT status = %d", resp.StatusCode)
	}
	// Temp and metadata files must not show up in the listing.
	if err := os.WriteFile(filepath.Join(dir, ".upload-leftover"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	resp, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	text := string(body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("listing status = %d", resp.StatusCode)
	}
	for _, want := range []string{"jq-1.8.2-1-x86_64.pkg.tar.zst", "extra.db", "accache"} {
		if !strings.Contains(text, want) {
			t.Errorf("listing missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, ".upload-leftover") || strings.Contains(text, ".meta") {
		t.Errorf("listing leaked hidden files:\n%s", text)
	}

	health, err := http.Get(srv.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	health.Body.Close()
	if health.StatusCode != http.StatusNoContent {
		t.Fatalf("health status = %d, want 204", health.StatusCode)
	}
}

func TestServerMissingAndRejectedRequests(t *testing.T) {
	_, srv, _ := newTestCache(t)
	resp, err := http.Get(srv.URL + "/missing.pkg.tar.zst")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing status = %d, want 404", resp.StatusCode)
	}

	for _, path := range []string{"/.hidden", "/..", "/bad%2Fkey", "/bad%20name"} {
		req, err := http.NewRequest(http.MethodGet, srv.URL, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.URL.Opaque = path // send the path without client-side cleaning
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("GET %s status = %d, want 400", path, resp.StatusCode)
		}
	}

	resp, err = http.Post(srv.URL+"/extra.db", "application/octet-stream", strings.NewReader("x"))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d, want 405", resp.StatusCode)
	}
	if allow := resp.Header.Get("Allow"); !strings.Contains(allow, "PUT") {
		t.Fatalf("Allow = %q, want PUT", allow)
	}
}
