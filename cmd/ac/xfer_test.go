package main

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

	"github.com/pirST/archconf/internal/cache"
)

func TestXferCommandDownloadsAndCaches(t *testing.T) {
	cacheHandler, err := cache.NewHandler(t.TempDir(), log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	cacheSrv := httptest.NewServer(cacheHandler)
	defer cacheSrv.Close()

	body := []byte("package-data")
	originSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"pkg"`)
		_, _ = w.Write(body)
	}))
	originURL := originSrv.URL + "/repo/os/x86_64/alsa-card-profiles-1:1.6.12-1-x86_64.pkg.tar.zst"
	dest := filepath.Join(t.TempDir(), "alsa-card-profiles-1:1.6.12-1-x86_64.pkg.tar.zst.part")

	var out, errOut bytes.Buffer
	code := run([]string{"_xfer", "--cache", cacheSrv.URL, originURL, dest}, nil, &out, &errOut)
	if code != 0 {
		t.Fatalf("_xfer exit code = %d, stderr = %s", code, errOut.String())
	}
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, body) {
		t.Fatalf("downloaded file = %q, %v; want %q", got, err, body)
	}

	// Once cached, the origin is no longer needed.
	originSrv.Close()
	dest2 := filepath.Join(t.TempDir(), "second.part")
	errOut.Reset()
	code = run([]string{"_xfer", "--cache", cacheSrv.URL, originURL, dest2}, nil, &out, &errOut)
	if code != 0 {
		t.Fatalf("cached _xfer exit code = %d, stderr = %s", code, errOut.String())
	}
	got, err = os.ReadFile(dest2)
	if err != nil || !bytes.Equal(got, body) {
		t.Fatalf("cached file = %q, %v; want %q", got, err, body)
	}
	if strings.Contains(errOut.String(), "cache") {
		t.Fatalf("unexpected cache warning on hit: %s", errOut.String())
	}
}

func TestXferCommandErrors(t *testing.T) {
	cacheURL := "http://127.0.0.1:1"
	originURL := "http://127.0.0.1:1/foo.pkg.tar.zst"
	cases := []struct {
		name string
		args []string
		code int
	}{
		{"missing cache", []string{"_xfer", originURL, "out"}, 2},
		{"missing args", []string{"_xfer", "--cache", cacheURL}, 2},
		{"empty cache", []string{"_xfer", "--cache", "", originURL, "out"}, 2},
		{"invalid cache URL", []string{"_xfer", "--cache", "ftp://cache", originURL, "out"}, 2},
		{"unsupported origin", []string{"_xfer", "--cache", cacheURL, "file:///tmp/foo.pkg.tar.zst", "out"}, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			code := run(tc.args, nil, &out, &errOut)
			if code != tc.code {
				t.Fatalf("exit code = %d, want %d; stderr: %s", code, tc.code, errOut.String())
			}
		})
	}
}

func TestXferCommandNotListedInHelp(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"update", "--help"}, nil, &out, &errOut); code != 0 {
		t.Fatalf("help exit code = %d", code)
	}
	if strings.Contains(out.String()+errOut.String(), "_xfer") {
		t.Fatalf("internal _xfer command leaked into public help")
	}
}

func TestXferCommandSuppressesMissingDatabaseSignature(t *testing.T) {
	cacheHandler, err := cache.NewHandler(t.TempDir(), log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	cacheSrv := httptest.NewServer(cacheHandler)
	defer cacheSrv.Close()
	originSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer originSrv.Close()

	dest := filepath.Join(t.TempDir(), "extra.db.sig.part")
	var out, errOut bytes.Buffer
	code := run([]string{"_xfer", "--cache", cacheSrv.URL, originSrv.URL + "/extra/os/x86_64/extra.db.sig", dest}, nil, &out, &errOut)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if errOut.Len() != 0 {
		t.Fatalf("stderr = %q, want no error for missing optional database signature", errOut.String())
	}

	errOut.Reset()
	code = run([]string{"_xfer", "--cache", cacheSrv.URL, originSrv.URL + "/jq-1.0-1-x86_64.pkg.tar.zst", filepath.Join(t.TempDir(), "pkg.part")}, nil, &out, &errOut)
	if code != 1 {
		t.Fatalf("package 404 exit code = %d, want 1", code)
	}
	if !strings.Contains(errOut.String(), "HTTP 404") {
		t.Fatalf("package 404 stderr = %q, want HTTP 404", errOut.String())
	}
}
