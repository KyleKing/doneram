package httpclient

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
)

const cachedHost = "api.github.com"

type cachedResponse struct {
	ETag   string      `json:"etag"`
	Header http.Header `json:"header"`
	Body   []byte      `json:"body"`
}

// cacheTransport answers a GitHub API GET from the last 200 it saw. Within
// a run a repeated URL costs nothing, and across runs a revalidation that
// returns 304 is not counted against the REST quota.
type cacheTransport struct {
	transport http.RoundTripper
	dir       string

	mu     sync.Mutex
	recent map[string]cachedResponse
}

func newCacheTransport(transport http.RoundTripper, dir string) *cacheTransport {
	return &cacheTransport{transport: transport, dir: dir, recent: make(map[string]cachedResponse)}
}

// defaultCacheDir is empty when the platform has no user cache directory,
// which leaves only the per-run cache.
func defaultCacheDir() string {
	dir, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "doneram", "http")
}

func (t *cacheTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodGet || req.URL.Host != cachedHost {
		return t.transport.RoundTrip(req)
	}

	sum := sha256.Sum256([]byte(req.URL.String() + "\x00" + req.Header.Get("Authorization")))
	key := hex.EncodeToString(sum[:])

	t.mu.Lock()
	entry, ok := t.recent[key]
	t.mu.Unlock()
	if ok {
		return entry.response(req, http.StatusOK, nil), nil
	}
	if entry, ok = t.load(key); ok {
		req = req.Clone(req.Context())
		req.Header.Set("If-None-Match", entry.ETag)
	}

	resp, err := t.transport.RoundTrip(req)
	if err != nil {
		return nil, err
	}

	switch {
	case resp.StatusCode == http.StatusNotModified && entry.ETag != "":
		_ = resp.Body.Close()
		t.remember(key, entry)
		return entry.response(req, http.StatusOK, resp.Header), nil
	case resp.StatusCode == http.StatusOK && resp.Header.Get("ETag") != "":
		body, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			return nil, err
		}
		fresh := cachedResponse{ETag: resp.Header.Get("ETag"), Header: resp.Header.Clone(), Body: body}
		t.remember(key, fresh)
		t.store(key, fresh)
		return fresh.response(req, http.StatusOK, nil), nil
	}
	return resp, nil
}

func (c cachedResponse) response(req *http.Request, status int, live http.Header) *http.Response {
	header := c.Header.Clone()
	for _, name := range []string{"X-Ratelimit-Limit", "X-Ratelimit-Remaining", "X-Ratelimit-Reset"} {
		if v := live.Get(name); v != "" {
			header.Set(name, v)
		}
	}
	return &http.Response{
		Status:        http.StatusText(status),
		StatusCode:    status,
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        header,
		Body:          io.NopCloser(bytes.NewReader(c.Body)),
		ContentLength: int64(len(c.Body)),
		Request:       req,
	}
}

func (t *cacheTransport) remember(key string, entry cachedResponse) {
	t.mu.Lock()
	t.recent[key] = entry
	t.mu.Unlock()
}

func (t *cacheTransport) load(key string) (cachedResponse, bool) {
	var entry cachedResponse
	if t.dir == "" {
		return entry, false
	}
	data, err := os.ReadFile(filepath.Join(t.dir, key))
	if err != nil || json.Unmarshal(data, &entry) != nil {
		return cachedResponse{}, false
	}
	return entry, entry.ETag != ""
}

func (t *cacheTransport) store(key string, entry cachedResponse) {
	if t.dir == "" {
		return
	}
	data, err := json.Marshal(entry)
	if err != nil || os.MkdirAll(t.dir, 0o700) != nil {
		return
	}
	tmp, err := os.CreateTemp(t.dir, key+".*")
	if err != nil {
		return
	}
	_, werr := tmp.Write(data)
	if cerr := tmp.Close(); werr != nil || cerr != nil || os.Rename(tmp.Name(), filepath.Join(t.dir, key)) != nil {
		_ = os.Remove(tmp.Name())
	}
}
