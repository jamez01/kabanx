package engine

import "testing"

func TestParseHTTPHeadersAndBody(t *testing.T) {
	raw := "HTTP/2.0 304 Not Modified\r\nETag: \"abc123\"\r\nX-Poll-Interval: 60\r\nLast-Modified: Wed, 23 Dec 2026 14:00:00 GMT\r\n\r\n"
	meta := parseHTTPHeadersAndBody(raw)
	if meta.StatusCode != 304 {
		t.Fatalf("expected 304, got %d", meta.StatusCode)
	}
	if meta.ETag != `"abc123"` {
		t.Fatalf("unexpected etag: %q", meta.ETag)
	}
	if meta.PollInterval != 60 {
		t.Fatalf("expected poll interval 60, got %d", meta.PollInterval)
	}
	if meta.LastModified == "" {
		t.Fatalf("expected Last-Modified parsed")
	}

	raw200 := "HTTP/2.0 200 OK\r\nETag: \"xyz\"\r\n\r\n[{\"id\":\"1\"}]"
	meta2 := parseHTTPHeadersAndBody(raw200)
	if meta2.StatusCode != 200 || meta2.Body != `[{"id":"1"}]` {
		t.Fatalf("unexpected 200 parse: %+v", meta2)
	}
}

func TestParseGitHubPRURL(t *testing.T) {
	repo, ok := parseGitHubPRURL("https://github.com/acme/widget/pull/42")
	if !ok || repo != "acme/widget" {
		t.Fatalf("expected acme/widget, got %q %v", repo, ok)
	}
	if _, ok := parseGitHubPRURL("https://github.com/acme/widget/issues/12"); ok {
		t.Fatalf("expected issue URL to return false")
	}
	if _, ok := parseGitHubPRURL("https://example.com/acme/widget/pull/42"); ok {
		t.Fatalf("expected non-github URL to return false")
	}
}
