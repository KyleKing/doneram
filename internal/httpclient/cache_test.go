package httpclient

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

type scripted struct {
	seen []string
	etag string
}

func (s *scripted) RoundTrip(req *http.Request) (*http.Response, error) {
	s.seen = append(s.seen, req.Header.Get("If-None-Match"))
	resp := &http.Response{Header: http.Header{"X-Ratelimit-Remaining": {"4000"}}, Request: req, Body: io.NopCloser(strings.NewReader(""))}
	if req.Header.Get("If-None-Match") == s.etag {
		resp.StatusCode = http.StatusNotModified
		return resp, nil
	}
	resp.StatusCode = http.StatusOK
	resp.Header.Set("ETag", s.etag)
	resp.Body = io.NopCloser(strings.NewReader(`["v1"]`))
	return resp, nil
}

func get(t *testing.T, rt http.RoundTripper) (string, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, "https://api.github.com/repos/o/r/releases", nil)
	resp, err := rt.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	return string(body), resp.Header.Get("X-Ratelimit-Remaining")
}

func TestCacheRevalidatesAcrossRunsAndServesRepeatsFromMemory(t *testing.T) {
	dir := t.TempDir()
	origin := &scripted{etag: `"abc"`}

	if body, _ := get(t, newCacheTransport(origin, dir)); body != `["v1"]` {
		t.Fatalf("first body = %q", body)
	}

	nextRun := newCacheTransport(origin, dir)
	body, remaining := get(t, nextRun)
	if body != `["v1"]` || remaining != "4000" {
		t.Fatalf("revalidated body = %q, remaining = %q, want the cached body with live quota headers", body, remaining)
	}
	get(t, nextRun)

	if want := []string{"", `"abc"`}; len(origin.seen) != 2 || origin.seen[0] != want[0] || origin.seen[1] != want[1] {
		t.Errorf("origin saw If-None-Match %q, want %q (the third read stays in memory)", origin.seen, want)
	}
}
