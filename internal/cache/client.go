package cache

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"
)

// ErrOriginNotFound is wrapped when an origin server answers 404. Pacman DB
// signatures are often absent (and optional), so the helper can suppress that
// expected error for .db.sig files.
var ErrOriginNotFound = errors.New("origin returned 404")

// NewHTTPClient returns the HTTP client used for cache and origin transfers.
// There is intentionally no overall request timeout because packages can be
// large; connection and response-header phases are bounded instead.
func NewHTTPClient() *http.Client {
	transport := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   15 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		IdleConnTimeout:       60 * time.Second,
		ForceAttemptHTTP2:     true,
	}
	return &http.Client{Transport: transport}
}

// Fetcher downloads one file from an origin, using an optional HTTP cache for
// storage and reuse.
type Fetcher struct {
	BaseURL *url.URL
	Client  *http.Client
	Stderr  io.Writer
}

// NewFetcher validates cacheBase and creates a Fetcher. An empty cacheBase is
// not allowed; callers that do not use a cache should not create a Fetcher.
func NewFetcher(cacheBase string, stderr io.Writer) (*Fetcher, error) {
	base, err := ValidateBaseURL(cacheBase)
	if err != nil {
		return nil, err
	}
	if stderr == nil {
		stderr = io.Discard
	}
	return &Fetcher{
		BaseURL: base,
		Client:  NewHTTPClient(),
		Stderr:  stderr,
	}, nil
}

// Fetch downloads originURL into dest. Package files are immutable and are
// served from the cache when present. Database files are revalidated against
// the origin before a cached copy is used. Files missing from the cache are
// downloaded from the origin and uploaded to the cache.
func (f *Fetcher) Fetch(ctx context.Context, originURL, dest string) error {
	key, err := KeyFromURL(originURL)
	if err != nil {
		return err
	}
	if IsDatabaseKey(key) {
		return f.fetchDatabase(ctx, originURL, key, dest)
	}
	return f.fetchPackage(ctx, originURL, key, dest)
}

func (f *Fetcher) warnf(format string, args ...any) {
	fmt.Fprintf(f.Stderr, "ac cache: "+format+"\n", args...)
}

func (f *Fetcher) fetchPackage(ctx context.Context, originURL, key, dest string) error {
	hit, err := f.downloadCacheFile(ctx, key, dest)
	if hit {
		return nil
	}
	if err != nil {
		f.warnf("cache unavailable for %s: %v; downloading from origin", key, err)
	}
	resp, err := f.getOrigin(ctx, originURL, Validators{})
	if err != nil {
		return fmt.Errorf("downloading %s: %w", originURL, err)
	}
	return f.saveOrigin(ctx, resp, originURL, key, dest)
}

func (f *Fetcher) fetchDatabase(ctx context.Context, originURL, key, dest string) error {
	cached, exists, err := f.headCache(ctx, key)
	if err != nil {
		f.warnf("cache unavailable for %s: %v; downloading from origin", key, err)
	}
	if exists && !cached.Empty() {
		return f.fetchDatabaseValidated(ctx, originURL, key, dest, cached)
	}
	return f.fetchDatabaseFromOrigin(ctx, originURL, key, dest)
}

func (f *Fetcher) fetchDatabaseValidated(ctx context.Context, originURL, key, dest string, cached Validators) error {
	resp, err := f.getOrigin(ctx, originURL, cached)
	if err != nil {
		return fmt.Errorf("downloading database %s: %w", originURL, err)
	}
	switch resp.StatusCode {
	case http.StatusNotModified:
		_ = resp.Body.Close()
		if err := f.fetchCacheToFile(ctx, key, dest); err != nil {
			f.warnf("cached database %s unavailable (%v); refetching from origin", key, err)
			return f.fetchDatabaseFromOrigin(ctx, originURL, key, dest)
		}
		return nil
	case http.StatusOK:
		if cached.Matches(ValidatorsFromHeader(resp.Header)) {
			// Some mirrors ignore conditional headers and return 200 with the
			// same validators. The cached copy is still current.
			_ = resp.Body.Close()
			if err := f.fetchCacheToFile(ctx, key, dest); err == nil {
				return nil
			}
			f.warnf("cached database %s unavailable; refetching from origin", key)
			return f.fetchDatabaseFromOrigin(ctx, originURL, key, dest)
		}
		defer func() { _ = resp.Body.Close() }()
		if err := writeFileAtomic(dest, resp.Body); err != nil {
			return fmt.Errorf("downloading database %s: %w", originURL, err)
		}
		f.upload(ctx, key, dest, ValidatorsFromHeader(resp.Header))
		return nil
	default:
		_ = resp.Body.Close()
		return originStatusError(originURL, resp)
	}
}

func (f *Fetcher) fetchDatabaseFromOrigin(ctx context.Context, originURL, key, dest string) error {
	resp, err := f.getOrigin(ctx, originURL, Validators{})
	if err != nil {
		return fmt.Errorf("downloading database %s: %w", originURL, err)
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return originStatusError(originURL, resp)
	}
	return f.saveOrigin(ctx, resp, originURL, key, dest)
}

// saveOrigin writes a 200 origin response to dest and uploads a copy to the
// cache. Upload failures are warnings, not download failures.
func (f *Fetcher) saveOrigin(ctx context.Context, resp *http.Response, originURL, key, dest string) error {
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return originStatusError(originURL, resp)
	}
	if err := writeFileAtomic(dest, resp.Body); err != nil {
		return fmt.Errorf("downloading %s: %w", originURL, err)
	}
	f.upload(ctx, key, dest, ValidatorsFromHeader(resp.Header))
	return nil
}

func originStatusError(originURL string, resp *http.Response) error {
	if resp.StatusCode == http.StatusNotFound {
		return fmt.Errorf("downloading %s: %w (HTTP %s)", originURL, ErrOriginNotFound, resp.Status)
	}
	return fmt.Errorf("downloading %s: HTTP %s", originURL, resp.Status)
}

func (f *Fetcher) getOrigin(ctx context.Context, originURL string, conditional Validators) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, originURL, nil)
	if err != nil {
		return nil, err
	}
	if conditional.ETag != "" {
		req.Header.Set("If-None-Match", conditional.ETag)
	}
	if conditional.LastModified != "" {
		req.Header.Set("If-Modified-Since", conditional.LastModified)
	}
	return f.Client.Do(req)
}

func (f *Fetcher) headCache(ctx context.Context, key string) (Validators, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, FileURL(f.BaseURL, key), nil)
	if err != nil {
		return Validators{}, false, err
	}
	resp, err := f.Client.Do(req)
	if err != nil {
		return Validators{}, false, err
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusOK:
		return ValidatorsFromHeader(resp.Header), true, nil
	case http.StatusNotFound:
		return Validators{}, false, nil
	default:
		return Validators{}, false, fmt.Errorf("cache returned HTTP %s", resp.Status)
	}
}

// downloadCacheFile fetches key from the cache into dest. It returns hit=true
// only when a complete cached file was written.
func (f *Fetcher) downloadCacheFile(ctx context.Context, key, dest string) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, FileURL(f.BaseURL, key), nil)
	if err != nil {
		return false, err
	}
	resp, err := f.Client.Do(req)
	if err != nil {
		return false, err
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusOK:
		if err := writeFileAtomic(dest, resp.Body); err != nil {
			return false, fmt.Errorf("writing cached %s: %w", key, err)
		}
		return true, nil
	case http.StatusNotFound:
		return false, nil
	default:
		return false, fmt.Errorf("cache returned HTTP %s", resp.Status)
	}
}

func (f *Fetcher) fetchCacheToFile(ctx context.Context, key, dest string) error {
	hit, err := f.downloadCacheFile(ctx, key, dest)
	if err != nil {
		return err
	}
	if !hit {
		return errors.New("not found in cache")
	}
	return nil
}

func (f *Fetcher) upload(ctx context.Context, key, path string, validators Validators) {
	if err := f.putCache(ctx, key, path, validators); err != nil {
		f.warnf("failed to store %s in cache: %v", key, err)
	}
}

func (f *Fetcher) putCache(ctx context.Context, key, path string, validators Validators) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, FileURL(f.BaseURL, key), file)
	if err != nil {
		return err
	}
	req.ContentLength = info.Size()
	req.Header.Set("Content-Type", "application/octet-stream")
	if validators.ETag != "" {
		req.Header.Set(HeaderOriginETag, validators.ETag)
	}
	if validators.LastModified != "" {
		req.Header.Set(HeaderOriginLastModified, validators.LastModified)
	}
	resp, err := f.Client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("cache returned HTTP %s", resp.Status)
	}
	return nil
}

// writeFileAtomic writes r to a temporary file in dest's directory and renames
// it to dest only after a successful copy. This prevents pacman from seeing a
// truncated file as complete.
func writeFileAtomic(dest string, r io.Reader) error {
	dir := filepath.Dir(dest)
	base := filepath.Base(dest)
	tmp, err := os.CreateTemp(dir, "."+base+".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if _, err := io.Copy(tmp, r); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, dest); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}
