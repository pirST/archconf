package cache

import (
	"net/http"
	"net/url"
	"testing"
)

func TestValidKey(t *testing.T) {
	for _, key := range []string{
		"jq-1.8.2-1-x86_64.pkg.tar.zst",
		"extra.db",
		"extra.db.sig",
		"foo+bar-1.0-1-any.pkg.tar.zst",
		"lib32-foo@test-1.0-1-x86_64.pkg.tar.zst",
		"alsa-card-profiles-1:1.6.12-1-x86_64.pkg.tar.zst",
		"kcontacts-1:6.33.0-1-x86_64.pkg.tar.zst.sig",
	} {
		if !ValidKey(key) {
			t.Errorf("ValidKey(%q) = false, want true", key)
		}
	}
	for _, key := range []string{
		"", ".", "..", ".meta", ".hidden", "a/b", "a\\b", "foo bar",
		"100%", "foo;bar", "foo?bar", "foo*bar", string(make([]byte, 256)),
	} {
		if ValidKey(key) {
			t.Errorf("ValidKey(%q) = true, want false", key)
		}
	}
}

func TestKeyFromURL(t *testing.T) {
	tests := []struct {
		raw  string
		want string
	}{
		{"https://geo.mirror.pkgbuild.com/extra/os/x86_64/extra.db", "extra.db"},
		{"https://mirror.example/jq-1.8.2-1-x86_64.pkg.tar.zst", "jq-1.8.2-1-x86_64.pkg.tar.zst"},
		{"https://mirror.example/alsa-card-profiles-1:1.6.12-1-x86_64.pkg.tar.zst", "alsa-card-profiles-1:1.6.12-1-x86_64.pkg.tar.zst"},
		{"https://mirror.example/kcontacts-1%3A6.33.0-1-x86_64.pkg.tar.zst.sig", "kcontacts-1:6.33.0-1-x86_64.pkg.tar.zst.sig"},
		{"http://mirror.example/path/foo+bar-1.0-1-any.pkg.tar.zst?token=1", "foo+bar-1.0-1-any.pkg.tar.zst"},
	}
	for _, tt := range tests {
		got, err := KeyFromURL(tt.raw)
		if err != nil {
			t.Errorf("KeyFromURL(%q) error: %v", tt.raw, err)
			continue
		}
		if got != tt.want {
			t.Errorf("KeyFromURL(%q) = %q, want %q", tt.raw, got, tt.want)
		}
	}
	for _, raw := range []string{
		"ftp://mirror.example/foo.pkg.tar.zst",
		"https://mirror.example/",
		"https://mirror.example",
		"https://mirror.example/a%2Fb.pkg.tar.zst",
		"https://mirror.example/bad%20name.pkg.tar.zst",
		"not a url",
	} {
		if got, err := KeyFromURL(raw); err == nil {
			t.Errorf("KeyFromURL(%q) = %q, want error", raw, got)
		}
	}
}

func TestIsDatabaseKey(t *testing.T) {
	for _, key := range []string{"core.db", "extra.db", "core.db.sig", "extra.files", "extra.files.sig"} {
		if !IsDatabaseKey(key) {
			t.Errorf("IsDatabaseKey(%q) = false, want true", key)
		}
	}
	for _, key := range []string{
		"jq-1.8.2-1-x86_64.pkg.tar.zst",
		"jq-1.8.2-1-x86_64.pkg.tar.zst.sig",
		"database.txt",
	} {
		if IsDatabaseKey(key) {
			t.Errorf("IsDatabaseKey(%q) = true, want false", key)
		}
	}
}

func TestValidateBaseURL(t *testing.T) {
	for _, raw := range []string{
		"http://cache.local:8080",
		"https://cache.local/prefix/",
		"http://192.168.1.10:8080/",
	} {
		u, err := ValidateBaseURL(raw)
		if err != nil {
			t.Errorf("ValidateBaseURL(%q) error: %v", raw, err)
			continue
		}
		if u.Path != "" && u.Path[len(u.Path)-1] == '/' {
			t.Errorf("ValidateBaseURL(%q) left a trailing slash: %q", raw, u.Path)
		}
	}
	for _, raw := range []string{
		"", "cache.local:8080", "ftp://cache.local", "http://",
		"http://cache.local?x=1", "http://cache.local#frag",
		"http://user:pass@cache.local", "http://cache.local/a b",
		" http://cache.local",
	} {
		if _, err := ValidateBaseURL(raw); err == nil {
			t.Errorf("ValidateBaseURL(%q) = nil error, want error", raw)
		}
	}
}

func TestFileURL(t *testing.T) {
	base, err := ValidateBaseURL("http://cache.local:8080/cache/")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := FileURL(base, "extra.db"), "http://cache.local:8080/cache/extra.db"; got != want {
		t.Fatalf("FileURL() = %q, want %q", got, want)
	}
	if got, want := FileURL(base, "foo+bar-1.0-1-any.pkg.tar.zst"), "http://cache.local:8080/cache/foo+bar-1.0-1-any.pkg.tar.zst"; got != want {
		t.Fatalf("FileURL() = %q, want %q", got, want)
	}
	if got, want := FileURL(base, "alsa-card-profiles-1:1.6.12-1-x86_64.pkg.tar.zst"), "http://cache.local:8080/cache/alsa-card-profiles-1:1.6.12-1-x86_64.pkg.tar.zst"; got != want {
		t.Fatalf("FileURL() = %q, want %q", got, want)
	}
}

func TestValidators(t *testing.T) {
	h := http.Header{}
	h.Set("ETag", `"v1"`)
	h.Set("Last-Modified", "Wed, 27 Dec 2026 10:00:00 GMT")
	v := ValidatorsFromHeader(h)
	if v.ETag != `"v1"` || v.LastModified != "Wed, 27 Dec 2026 10:00:00 GMT" {
		t.Fatalf("ValidatorsFromHeader() = %#v", v)
	}
	if !v.Matches(Validators{ETag: `"v1"`, LastModified: "other"}) {
		t.Fatal("ETag match should win over a different Last-Modified")
	}
	if v.Matches(Validators{ETag: `"v2"`}) {
		t.Fatal("different ETags should not match")
	}
	lm := Validators{LastModified: "Wed, 27 Dec 2026 10:00:00 GMT"}
	if !lm.Matches(Validators{LastModified: "Wed, 27 Dec 2026 10:00:00 GMT"}) {
		t.Fatal("matching Last-Modified should match")
	}
	if lm.Matches(Validators{ETag: `"v1"`}) {
		t.Fatal("Last-Modified should not match an ETag-only validator")
	}
	// Header cleaning must not allow response splitting.
	bad := ValidatorsFromHeader(http.Header{"Etag": {"\"x\"\r\nInjected: 1"}})
	if bad.ETag != "\"x\"Injected: 1" {
		t.Fatalf("validator was not cleaned: %q", bad.ETag)
	}
}

func TestFileURLResolvesPrefix(t *testing.T) {
	base, err := url.Parse("http://cache.local:8080/cache")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := FileURL(base, "core.db"), "http://cache.local:8080/cache/core.db"; got != want {
		t.Fatalf("FileURL() = %q, want %q", got, want)
	}
}
