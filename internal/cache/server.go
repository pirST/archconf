package cache

import (
	"encoding/json"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Handler is the HTTP cache service. It stores flat files in Dir and keeps
// origin validators for files in Dir/.meta.
//
// Routes:
//
//	GET  /                 HTML listing of cached files
//	GET  /healthz          health check
//	GET  /<file>           download a cached file
//	HEAD /<file>           metadata, ETag and Last-Modified for a cached file
//	PUT  /<file>           upload a file (create or replace)
//
// The service is intentionally unauthenticated; run it only on a trusted
// network or behind an authenticating reverse proxy.
type Handler struct {
	Dir    string
	Logger *log.Logger
}

// NewHandler prepares Dir (and its metadata directory) and returns a Handler.
func NewHandler(dir string, logger *log.Logger) (*Handler, error) {
	if dir == "" {
		return nil, fmt.Errorf("cache directory is empty")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("creating cache directory: %w", err)
	}
	if err := os.MkdirAll(filepath.Join(dir, ".meta"), 0o755); err != nil {
		return nil, fmt.Errorf("creating cache metadata directory: %w", err)
	}
	if logger == nil {
		logger = log.New(io.Discard, "", 0)
	}
	return &Handler{Dir: dir, Logger: logger}, nil
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/healthz":
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			methodNotAllowed(w, "GET, HEAD")
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	case "/":
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			methodNotAllowed(w, "GET, HEAD")
			return
		}
		h.list(w, r)
		return
	}

	key, err := keyFromPath(r.URL.Path)
	if err != nil {
		http.Error(w, "invalid cache key", http.StatusBadRequest)
		return
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		h.get(w, r, key)
	case http.MethodPut:
		h.put(w, r, key)
	default:
		methodNotAllowed(w, "GET, HEAD, PUT")
	}
}

func keyFromPath(p string) (string, error) {
	key := strings.TrimPrefix(p, "/")
	if strings.Contains(key, "/") || !ValidKey(key) {
		return "", fmt.Errorf("invalid key %q", p)
	}
	return key, nil
}

func methodNotAllowed(w http.ResponseWriter, allow string) {
	w.Header().Set("Allow", allow)
	http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request, key string) {
	path := filepath.Join(h.Dir, key)
	file, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			http.NotFound(w, r)
			return
		}
		h.Logger.Printf("GET %s: %v", key, err)
		http.Error(w, "cannot read cached file", http.StatusInternalServerError)
		return
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}

	validators := h.readMeta(key)
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	if validators.ETag != "" {
		w.Header().Set("ETag", validators.ETag)
	}
	if validators.LastModified != "" {
		w.Header().Set("Last-Modified", validators.LastModified)
	}
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	if _, err := io.Copy(w, file); err != nil {
		h.Logger.Printf("GET %s: %v", key, err)
	}
}

func (h *Handler) put(w http.ResponseWriter, r *http.Request, key string) {
	tmp, err := os.CreateTemp(h.Dir, ".upload-*")
	if err != nil {
		h.Logger.Printf("PUT %s: %v", key, err)
		http.Error(w, "cannot create temporary file", http.StatusInternalServerError)
		return
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	size, err := io.Copy(tmp, r.Body)
	if err != nil {
		cleanup()
		h.Logger.Printf("PUT %s: %v", key, err)
		http.Error(w, "cannot read upload", http.StatusBadRequest)
		return
	}
	if err := tmp.Chmod(0o644); err != nil {
		cleanup()
		h.Logger.Printf("PUT %s: %v", key, err)
		http.Error(w, "cannot write cache file", http.StatusInternalServerError)
		return
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		h.Logger.Printf("PUT %s: %v", key, err)
		http.Error(w, "cannot write cache file", http.StatusInternalServerError)
		return
	}

	validators := Validators{
		ETag:         cleanValidator(r.Header.Get(HeaderOriginETag)),
		LastModified: cleanValidator(r.Header.Get(HeaderOriginLastModified)),
	}
	metaTmp, err := h.writeMetaTemp(key, validators)
	if err != nil {
		_ = os.Remove(tmpName)
		h.Logger.Printf("PUT %s: %v", key, err)
		http.Error(w, "cannot write cache metadata", http.StatusInternalServerError)
		return
	}
	if err := os.Rename(tmpName, filepath.Join(h.Dir, key)); err != nil {
		_ = os.Remove(tmpName)
		_ = os.Remove(metaTmp)
		h.Logger.Printf("PUT %s: %v", key, err)
		http.Error(w, "cannot store cache file", http.StatusInternalServerError)
		return
	}
	if err := os.Rename(metaTmp, h.metaPath(key)); err != nil {
		_ = os.Remove(metaTmp)
		_ = os.Remove(filepath.Join(h.Dir, key))
		h.Logger.Printf("PUT %s: %v", key, err)
		http.Error(w, "cannot store cache metadata", http.StatusInternalServerError)
		return
	}
	h.Logger.Printf("PUT %s (%d bytes)", key, size)
	w.WriteHeader(http.StatusCreated)
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	entries, err := os.ReadDir(h.Dir)
	if err != nil {
		h.Logger.Printf("GET /: %v", err)
		http.Error(w, "cannot list cache", http.StatusInternalServerError)
		return
	}
	type entry struct {
		name string
		size int64
	}
	var files []entry
	for _, e := range entries {
		if e.IsDir() || !ValidKey(e.Name()) {
			continue
		}
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		files = append(files, entry{name: e.Name(), size: info.Size()})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].name < files[j].name })

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	fmt.Fprint(w, "<!doctype html><html><head><meta charset=\"utf-8\"><title>accache</title></head><body>\n")
	fmt.Fprint(w, "<h1>accache</h1>\n")
	if len(files) == 0 {
		fmt.Fprint(w, "<p>Cache is empty.</p>\n")
	} else {
		fmt.Fprint(w, "<ul>\n")
		for _, f := range files {
			name := html.EscapeString(f.name)
			link := html.EscapeString("/" + f.name)
			fmt.Fprintf(w, "<li><a href=\"%s\">%s</a> (%s bytes)</li>\n", link, name, strconv.FormatInt(f.size, 10))
		}
		fmt.Fprint(w, "</ul>\n")
	}
	fmt.Fprint(w, "</body></html>\n")
}

func (h *Handler) metaPath(key string) string {
	return filepath.Join(h.Dir, ".meta", key+".json")
}

func (h *Handler) readMeta(key string) Validators {
	data, err := os.ReadFile(h.metaPath(key))
	if err != nil {
		return Validators{}
	}
	var meta struct {
		ETag         string `json:"etag,omitempty"`
		LastModified string `json:"last_modified,omitempty"`
	}
	if err := json.Unmarshal(data, &meta); err != nil {
		return Validators{}
	}
	return Validators{
		ETag:         cleanValidator(meta.ETag),
		LastModified: cleanValidator(meta.LastModified),
	}
}

func (h *Handler) writeMetaTemp(key string, v Validators) (string, error) {
	metaDir := filepath.Join(h.Dir, ".meta")
	tmp, err := os.CreateTemp(metaDir, ".meta-*")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	data, err := json.Marshal(v)
	if err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return "", err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return "", err
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return "", err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return "", err
	}
	return tmpName, nil
}
