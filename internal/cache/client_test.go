package cache

import (
	"bytes"
	"context"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type countingHandler struct {
	next http.Handler
	mu   sync.Mutex
	by   map[string]int
}

func newCountingHandler(next http.Handler) *countingHandler {
	return &countingHandler{next: next, by: map[string]int{}}
}

func (c *countingHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	c.by[r.Method]++
	c.mu.Unlock()
	c.next.ServeHTTP(w, r)
}

func (c *countingHandler) count(method string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.by[method]
}

type originState struct {
	mu                sync.Mutex
	body              []byte
	etag              string
	lastModified      string
	ignoreConditional bool
	fail              bool
	requests          int
	sawConditional    bool
}

func (s *originState) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests++
	if s.fail {
		http.Error(w, "origin unavailable", http.StatusServiceUnavailable)
		return
	}
	etagHeader := r.Header.Get("If-None-Match")
	lmHeader := r.Header.Get("If-Modified-Since")
	if etagHeader != "" || lmHeader != "" {
		s.sawConditional = true
	}
	matches := !s.ignoreConditional &&
		((s.etag != "" && etagHeader == s.etag) ||
			(s.lastModified != "" && lmHeader == s.lastModified))
	if matches {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	if s.etag != "" {
		w.Header().Set("ETag", s.etag)
	}
	if s.lastModified != "" {
		w.Header().Set("Last-Modified", s.lastModified)
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(s.body)
}

func (s *originState) set(body []byte, etag, lastModified string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.body = body
	s.etag = etag
	s.lastModified = lastModified
}

func (s *originState) setFail(fail bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fail = fail
}

func (s *originState) requestCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.requests
}

func (s *originState) conditionalSeen() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sawConditional
}

type testCache struct {
	dir      string
	server   *httptest.Server
	counts   *countingHandler
	handler  *Handler
	origin   *originState
	originSV *httptest.Server
}

func newClientTest(t *testing.T) *testCache {
	t.Helper()
	dir := t.TempDir()
	handler, err := NewHandler(dir, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	counts := newCountingHandler(handler)
	server := httptest.NewServer(counts)
	origin := &originState{}
	originSV := httptest.NewServer(origin)
	t.Cleanup(func() {
		server.Close()
		originSV.Close()
	})
	return &testCache{dir: dir, server: server, counts: counts, handler: handler, origin: origin, originSV: originSV}
}

func (tc *testCache) fetcher(t *testing.T) (*Fetcher, *bytes.Buffer) {
	t.Helper()
	var stderr bytes.Buffer
	f, err := NewFetcher(tc.server.URL, &stderr)
	if err != nil {
		t.Fatalf("NewFetcher() error: %v", err)
	}
	return f, &stderr
}

func (tc *testCache) originURL(file string) string {
	return tc.originSV.URL + "/repo/os/x86_64/" + file
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}
	return data
}

func TestFetchPackageCachesAndReuses(t *testing.T) {
	tc := newClientTest(t)
	body := []byte("fake-package-archive")
	tc.origin.set(body, `"pkg1"`, "Wed, 27 Dec 2026 10:00:00 GMT")
	f, stderr := tc.fetcher(t)
	dir := t.TempDir()
	dest1 := filepath.Join(dir, "jq-1.8.2-1-x86_64.pkg.tar.zst.part")
	originURL := tc.originURL("jq-1.8.2-1-x86_64.pkg.tar.zst")

	if err := f.Fetch(context.Background(), originURL, dest1); err != nil {
		t.Fatalf("first Fetch() error: %v", err)
	}
	if got := readFile(t, dest1); !bytes.Equal(got, body) {
		t.Fatalf("first file = %q, want %q", got, body)
	}
	if got := string(readFile(t, filepath.Join(tc.dir, "jq-1.8.2-1-x86_64.pkg.tar.zst"))); got != string(body) {
		t.Fatalf("cached file = %q, want %q", got, body)
	}
	if tc.origin.requestCount() != 1 {
		t.Fatalf("origin requests = %d, want 1", tc.origin.requestCount())
	}
	if stderr.Len() != 0 {
		t.Fatalf("unexpected warnings: %s", stderr.String())
	}

	// The origin is no longer needed: the second fetch must come from cache.
	tc.origin.setFail(true)
	dest2 := filepath.Join(dir, "second.part")
	if err := f.Fetch(context.Background(), originURL, dest2); err != nil {
		t.Fatalf("second Fetch() error: %v", err)
	}
	if got := readFile(t, dest2); !bytes.Equal(got, body) {
		t.Fatalf("second file = %q, want %q", got, body)
	}
	if tc.origin.requestCount() != 1 {
		t.Fatalf("origin contacted again on cache hit: requests = %d", tc.origin.requestCount())
	}
	if tc.counts.count(http.MethodGet) < 2 {
		t.Fatalf("cache GET count = %d, want at least 2", tc.counts.count(http.MethodGet))
	}
}

func TestFetchPackageCacheUnavailableFallsBackToOrigin(t *testing.T) {
	tc := newClientTest(t)
	body := []byte("package")
	tc.origin.set(body, "", "")
	f, stderr := tc.fetcher(t)
	tc.server.Close() // cache is down

	dest := filepath.Join(t.TempDir(), "pkg.part")
	if err := f.Fetch(context.Background(), tc.originURL("pkg-1.0-1-any.pkg.tar.zst"), dest); err != nil {
		t.Fatalf("Fetch() error: %v", err)
	}
	if got := readFile(t, dest); !bytes.Equal(got, body) {
		t.Fatalf("file = %q, want %q", got, body)
	}
	if !strings.Contains(stderr.String(), "cache unavailable") {
		t.Fatalf("stderr = %q, want cache warning", stderr.String())
	}
	if !strings.Contains(stderr.String(), "failed to store") {
		t.Fatalf("stderr = %q, want upload warning", stderr.String())
	}
}

func TestFetchPackageUploadFailureIsWarning(t *testing.T) {
	dir := t.TempDir()
	handler, err := NewHandler(dir, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	cacheSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			http.Error(w, "read-only cache", http.StatusInternalServerError)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	defer cacheSrv.Close()
	origin := &originState{body: []byte("pkg")}
	originSrv := httptest.NewServer(origin)
	defer originSrv.Close()
	var stderr bytes.Buffer
	f, err := NewFetcher(cacheSrv.URL, &stderr)
	if err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "pkg.part")
	if err := f.Fetch(context.Background(), originSrv.URL+"/pkg-1.0-1-any.pkg.tar.zst", dest); err != nil {
		t.Fatalf("Fetch() error: %v", err)
	}
	if got := readFile(t, dest); string(got) != "pkg" {
		t.Fatalf("file = %q", got)
	}
	if !strings.Contains(stderr.String(), "failed to store") {
		t.Fatalf("stderr = %q, want upload warning", stderr.String())
	}
}

func TestFetchPackageWithEpochFilename(t *testing.T) {
	tc := newClientTest(t)
	key := "alsa-card-profiles-1:1.6.12-1-x86_64.pkg.tar.zst"
	body := []byte("epoch-package")
	tc.origin.set(body, `"epoch-pkg"`, "")
	f, stderr := tc.fetcher(t)
	dir := t.TempDir()
	dest1 := filepath.Join(dir, key+".part")
	originURL := tc.originURL(key)

	if err := f.Fetch(context.Background(), originURL, dest1); err != nil {
		t.Fatalf("first Fetch() error: %v", err)
	}
	if got := readFile(t, dest1); !bytes.Equal(got, body) {
		t.Fatalf("first file = %q, want %q", got, body)
	}
	if got := readFile(t, filepath.Join(tc.dir, key)); !bytes.Equal(got, body) {
		t.Fatalf("cached file = %q, want %q", got, body)
	}

	tc.origin.setFail(true)
	dest2 := filepath.Join(dir, "second.part")
	if err := f.Fetch(context.Background(), originURL, dest2); err != nil {
		t.Fatalf("second Fetch() error: %v", err)
	}
	if got := readFile(t, dest2); !bytes.Equal(got, body) {
		t.Fatalf("second file = %q, want %q", got, body)
	}
	if stderr.Len() != 0 {
		t.Fatalf("unexpected warnings: %s", stderr.String())
	}
}

func TestFetchDatabaseRevalidatesAndUsesCache(t *testing.T) {
	tc := newClientTest(t)
	v1 := []byte("database-v1")
	v2 := []byte("database-v2")
	lm1 := "Wed, 27 Dec 2026 10:00:00 GMT"
	lm2 := "Thu, 28 Dec 2026 11:00:00 GMT"
	tc.origin.set(v1, `"db-v1"`, lm1)
	f, stderr := tc.fetcher(t)
	originURL := tc.originURL("extra.db")
	dir := t.TempDir()

	dest1 := filepath.Join(dir, "extra.db.part")
	if err := f.Fetch(context.Background(), originURL, dest1); err != nil {
		t.Fatalf("first Fetch() error: %v", err)
	}
	if got := readFile(t, dest1); !bytes.Equal(got, v1) {
		t.Fatalf("first database = %q, want %q", got, v1)
	}
	if tc.origin.requestCount() != 1 {
		t.Fatalf("origin requests = %d, want 1", tc.origin.requestCount())
	}

	// Same database: the helper revalidates with the origin, gets 304 and
	// serves the cached copy instead of downloading the body from the origin.
	dest2 := filepath.Join(dir, "extra-2.db.part")
	if err := f.Fetch(context.Background(), originURL, dest2); err != nil {
		t.Fatalf("second Fetch() error: %v", err)
	}
	if got := readFile(t, dest2); !bytes.Equal(got, v1) {
		t.Fatalf("second database = %q, want %q", got, v1)
	}
	if tc.origin.requestCount() != 2 {
		t.Fatalf("origin requests = %d, want 2", tc.origin.requestCount())
	}
	if !tc.origin.conditionalSeen() {
		t.Fatal("origin did not receive conditional headers")
	}
	if tc.counts.count(http.MethodHead) < 1 {
		t.Fatalf("cache HEAD count = %d, want at least 1", tc.counts.count(http.MethodHead))
	}
	if stderr.Len() != 0 {
		t.Fatalf("unexpected warnings: %s", stderr.String())
	}

	// Origin changed: fetch the new database and replace the cached copy.
	tc.origin.set(v2, `"db-v2"`, lm2)
	dest3 := filepath.Join(dir, "extra-3.db.part")
	if err := f.Fetch(context.Background(), originURL, dest3); err != nil {
		t.Fatalf("third Fetch() error: %v", err)
	}
	if got := readFile(t, dest3); !bytes.Equal(got, v2) {
		t.Fatalf("third database = %q, want %q", got, v2)
	}
	if got := readFile(t, filepath.Join(tc.dir, "extra.db")); !bytes.Equal(got, v2) {
		t.Fatalf("cached database = %q, want %q", got, v2)
	}
	meta := tc.handler.readMeta("extra.db")
	if meta.ETag != `"db-v2"` || meta.LastModified != lm2 {
		t.Fatalf("cached validators = %#v", meta)
	}

	// A later request revalidates against v2 and is served from cache.
	dest4 := filepath.Join(dir, "extra-4.db.part")
	if err := f.Fetch(context.Background(), originURL, dest4); err != nil {
		t.Fatalf("fourth Fetch() error: %v", err)
	}
	if got := readFile(t, dest4); !bytes.Equal(got, v2) {
		t.Fatalf("fourth database = %q, want %q", got, v2)
	}
	if tc.origin.requestCount() != 4 {
		t.Fatalf("origin requests = %d, want 4", tc.origin.requestCount())
	}
}

func TestFetchDatabaseMirrorIgnoresConditionalHeaders(t *testing.T) {
	tc := newClientTest(t)
	body := []byte("database")
	tc.origin.set(body, `"db-v1"`, "")
	f, _ := tc.fetcher(t)
	originURL := tc.originURL("core.db")
	dir := t.TempDir()
	if err := f.Fetch(context.Background(), originURL, filepath.Join(dir, "first.part")); err != nil {
		t.Fatalf("first Fetch() error: %v", err)
	}

	// The origin answers conditional requests with 200 and the same ETag. The
	// helper should still use the cached file instead of downloading it again.
	tc.origin.mu.Lock()
	tc.origin.ignoreConditional = true
	tc.origin.mu.Unlock()
	putBefore := tc.counts.count(http.MethodPut)
	getBefore := tc.counts.count(http.MethodGet)
	dest := filepath.Join(dir, "second.part")
	if err := f.Fetch(context.Background(), originURL, dest); err != nil {
		t.Fatalf("second Fetch() error: %v", err)
	}
	if got := readFile(t, dest); !bytes.Equal(got, body) {
		t.Fatalf("database = %q, want %q", got, body)
	}
	if got := tc.counts.count(http.MethodGet); got != getBefore+1 {
		t.Fatalf("cache GET count = %d, want %d (cached copy should be used)", got, getBefore+1)
	}
	if got := tc.counts.count(http.MethodPut); got != putBefore {
		t.Fatalf("cache PUT count = %d, want %d (no re-upload expected)", got, putBefore)
	}
	if tc.origin.requestCount() != 2 {
		t.Fatalf("origin requests = %d, want 2", tc.origin.requestCount())
	}
}

func TestFetchDatabaseWithoutValidatorsAlwaysUsesOrigin(t *testing.T) {
	tc := newClientTest(t)
	body := []byte("database-no-validators")
	tc.origin.set(body, "", "")
	f, _ := tc.fetcher(t)
	originURL := tc.originURL("core.db")
	dir := t.TempDir()
	for i := 0; i < 2; i++ {
		dest := filepath.Join(dir, "db-"+string(rune('a'+i))+".part")
		if err := f.Fetch(context.Background(), originURL, dest); err != nil {
			t.Fatalf("Fetch() #%d error: %v", i+1, err)
		}
		if got := readFile(t, dest); !bytes.Equal(got, body) {
			t.Fatalf("Fetch() #%d database = %q", i+1, got)
		}
	}
	if tc.origin.requestCount() != 2 {
		t.Fatalf("origin requests = %d, want 2 (no validators means no cache reuse)", tc.origin.requestCount())
	}
	if tc.counts.count(http.MethodGet) != 0 {
		t.Fatalf("cache GET count = %d, want 0", tc.counts.count(http.MethodGet))
	}
}

func TestFetchDatabaseOriginFailureDoesNotServeStaleCache(t *testing.T) {
	tc := newClientTest(t)
	tc.origin.set([]byte("database-v1"), `"db-v1"`, "Wed, 27 Dec 2026 10:00:00 GMT")
	f, _ := tc.fetcher(t)
	originURL := tc.originURL("extra.db")
	dir := t.TempDir()
	if err := f.Fetch(context.Background(), originURL, filepath.Join(dir, "first.part")); err != nil {
		t.Fatalf("first Fetch() error: %v", err)
	}
	tc.origin.setFail(true)
	dest := filepath.Join(dir, "second.part")
	err := f.Fetch(context.Background(), originURL, dest)
	if err == nil {
		t.Fatalf("Fetch() succeeded while origin is unavailable; stale cache must not be served for databases")
	}
	if _, statErr := os.Stat(dest); !os.IsNotExist(statErr) {
		t.Fatalf("destination exists after failed fetch: %v", statErr)
	}
}

func TestFetchDatabaseCacheUnavailableFallsBackToOrigin(t *testing.T) {
	tc := newClientTest(t)
	body := []byte("database")
	tc.origin.set(body, "", "")
	f, stderr := tc.fetcher(t)
	tc.server.Close()
	dest := filepath.Join(t.TempDir(), "extra.db.part")
	if err := f.Fetch(context.Background(), tc.originURL("extra.db"), dest); err != nil {
		t.Fatalf("Fetch() error: %v", err)
	}
	if got := readFile(t, dest); !bytes.Equal(got, body) {
		t.Fatalf("database = %q, want %q", got, body)
	}
	if !strings.Contains(stderr.String(), "cache unavailable") {
		t.Fatalf("stderr = %q, want cache warning", stderr.String())
	}
}

func TestFetchRejectsUnsupportedOrigin(t *testing.T) {
	tc := newClientTest(t)
	f, _ := tc.fetcher(t)
	dest := filepath.Join(t.TempDir(), "file.part")
	for _, origin := range []string{
		"ftp://mirror.example/foo.pkg.tar.zst",
		"file:///tmp/foo.pkg.tar.zst",
		tc.originSV.URL + "/",
	} {
		if err := f.Fetch(context.Background(), origin, dest); err == nil {
			t.Errorf("Fetch(%q) = nil error, want error", origin)
		}
	}
}

func TestTempFilesAreCleanedUp(t *testing.T) {
	dir := t.TempDir()
	dest := filepath.Join(dir, "out.part")
	failing := io.MultiReader(strings.NewReader("partial"), errReader{})
	if err := writeFileAtomic(dest, failing); err == nil {
		t.Fatal("writeFileAtomic() = nil error, want copy error")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("temporary files left behind: %v", entries)
	}
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }
