// Package cache implements the HTTP transfer cache used for pacman packages
// and sync databases.
//
// The cache service is intentionally a dumb store: clients upload downloaded
// files with a PUT request and download them with GET requests. The client
// decides when a cached file may be reused; in particular, package files are
// treated as immutable, while database files are revalidated against their
// origin server before the cached copy is used.
package cache

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"strings"
)

const (
	// HeaderOriginETag carries the origin server's ETag through an upload so
	// that later downloads can revalidate the cached database.
	HeaderOriginETag = "X-Origin-ETag"
	// HeaderOriginLastModified carries the origin server's Last-Modified value.
	HeaderOriginLastModified = "X-Origin-Last-Modified"
)

// Validators are the HTTP cache validators of an origin file.
type Validators struct {
	ETag         string `json:"etag,omitempty"`
	LastModified string `json:"last_modified,omitempty"`
}

// Empty reports whether neither validator is present.
func (v Validators) Empty() bool {
	return v.ETag == "" && v.LastModified == ""
}

// ValidatorsFromHeader extracts validators from an origin response.
func ValidatorsFromHeader(h http.Header) Validators {
	return Validators{
		ETag:         cleanValidator(h.Get("ETag")),
		LastModified: cleanValidator(h.Get("Last-Modified")),
	}
}

// Matches reports whether origin and cached describe the same version. ETag is
// preferred when both sides have it; otherwise Last-Modified is compared.
func (v Validators) Matches(origin Validators) bool {
	if v.ETag != "" && origin.ETag != "" {
		return v.ETag == origin.ETag
	}
	if v.LastModified != "" && origin.LastModified != "" {
		return v.LastModified == origin.LastModified
	}
	return false
}

func cleanValidator(value string) string {
	value = strings.TrimSpace(value)
	if len(value) > 512 {
		value = value[:512]
	}
	value = strings.ReplaceAll(value, "\r", "")
	value = strings.ReplaceAll(value, "\n", "")
	return value
}

// ValidateBaseURL validates and normalizes the cache base URL.
func ValidateBaseURL(raw string) (*url.URL, error) {
	if strings.TrimSpace(raw) != raw || raw == "" {
		return nil, errors.New("cache URL is empty or contains surrounding whitespace")
	}
	if strings.ContainsAny(raw, " \t\r\n") {
		return nil, errors.New("cache URL must not contain whitespace")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid cache URL: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("cache URL must use http or https, got %q", u.Scheme)
	}
	if u.Host == "" {
		return nil, errors.New("cache URL has no host")
	}
	if u.User != nil {
		return nil, errors.New("cache URL must not contain userinfo")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("cache URL must not contain a query or fragment")
	}
	u.Path = strings.TrimSuffix(u.Path, "/")
	u.RawPath = ""
	return u, nil
}

// FileURL returns the cache URL for a cache key under base.
func FileURL(base *url.URL, key string) string {
	u := *base
	u.Path = strings.TrimSuffix(base.Path, "/") + "/" + key
	u.RawPath = ""
	u.RawQuery = ""
	u.Fragment = ""
	return u.String()
}

// ValidKey reports whether key is a safe flat cache filename.
func ValidKey(key string) bool {
	if key == "" || len(key) > 255 || key == "." || key == ".." || strings.HasPrefix(key, ".") {
		return false
	}
	for _, r := range key {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		// Colons appear in package filenames for epochs (for example
		// "alsa-card-profiles-1:1.6.12-1-x86_64.pkg.tar.zst").
		case r == '.', r == '_', r == '+', r == '~', r == '-', r == '@', r == ':':
		default:
			return false
		}
	}
	return true
}

// KeyFromURL extracts the cache key (the final URL path segment) from an
// origin URL. Only HTTP(S) origins are supported.
func KeyFromURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("invalid origin URL: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("unsupported origin URL scheme %q (cache supports http/https only)", u.Scheme)
	}
	if u.Host == "" {
		return "", errors.New("origin URL has no host")
	}
	escapedPath := u.EscapedPath()
	if escapedPath == "" || strings.HasSuffix(escapedPath, "/") {
		return "", errors.New("origin URL has no filename")
	}
	key, err := url.PathUnescape(path.Base(escapedPath))
	if err != nil {
		return "", fmt.Errorf("invalid origin filename: %w", err)
	}
	if !ValidKey(key) {
		return "", fmt.Errorf("unsupported cache key %q from origin URL", key)
	}
	return key, nil
}

// IsDatabaseKey reports whether key names a pacman database (or its signature
// or files database), which must be revalidated before being served from cache.
func IsDatabaseKey(key string) bool {
	for _, suffix := range []string{".db", ".db.sig", ".files", ".files.sig"} {
		if strings.HasSuffix(key, suffix) {
			return true
		}
	}
	return false
}
