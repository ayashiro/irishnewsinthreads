package gemini

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSplitBodyAndSources(t *testing.T) {
	raw := "🇮🇪 アイルランド生活ニュース（11/29）\n・天気：強風警報が出ています。\n---SOURCES---\n- https://www.rte.ie/news/2026/1129/weather/\n・ https://www.irishtimes.com/ireland/housing/ (source)\nnot a url\n* http://met.ie/warnings.\n"

	body, urls := splitBodyAndSources(raw)

	wantBody := "🇮🇪 アイルランド生活ニュース（11/29）\n・天気：強風警報が出ています。"
	if body != wantBody {
		t.Errorf("body = %q, want %q", body, wantBody)
	}

	wantURLs := []string{
		"https://www.rte.ie/news/2026/1129/weather/",
		"https://www.irishtimes.com/ireland/housing/",
		"http://met.ie/warnings",
	}
	if len(urls) != len(wantURLs) {
		t.Fatalf("len(urls) = %d, want %d (%v)", len(urls), len(wantURLs), urls)
	}
	for i := range wantURLs {
		if urls[i] != wantURLs[i] {
			t.Errorf("urls[%d] = %q, want %q", i, urls[i], wantURLs[i])
		}
	}
}

func TestSplitBodyAndSourcesWithoutSeparator(t *testing.T) {
	body, urls := splitBodyAndSources("  plain body text  ")
	if body != "plain body text" {
		t.Errorf("body = %q, want %q", body, "plain body text")
	}
	if len(urls) != 0 {
		t.Errorf("urls = %v, want empty", urls)
	}
}

func TestTruncateRunes(t *testing.T) {
	tests := []struct {
		name     string
		in       string
		maxRunes int
		want     string
	}{
		{name: "within limit", in: "あいうえお", maxRunes: 5, want: "あいうえお"},
		{name: "over limit multibyte", in: "あいうえおか", maxRunes: 5, want: "あいうえ…"},
		{name: "single rune limit", in: "あいう", maxRunes: 1, want: "あ"},
		{name: "zero limit", in: "abc", maxRunes: 0, want: ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := truncateRunes(tc.in, tc.maxRunes); got != tc.want {
				t.Errorf("truncateRunes(%q, %d) = %q, want %q", tc.in, tc.maxRunes, got, tc.want)
			}
		})
	}
}

func TestFetchIrelandNewsHeadlinesSuccess(t *testing.T) {
	promptsDir := t.TempDir()
	promptContent := "Date={{.Date}} Count={{.Count}}"
	if err := os.WriteFile(filepath.Join(promptsDir, "ireland_news_ja.txt"), []byte(promptContent), 0o600); err != nil {
		t.Fatalf("write prompt: %v", err)
	}

	var receivedPrompt string
	var receivedAPIKey string
	var receivedPath string

	apiServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedAPIKey = r.Header.Get("x-goog-api-key")
		receivedPath = r.URL.Path

		var req generateRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
		}
		if len(req.Contents) > 0 && len(req.Contents[0].Parts) > 0 {
			receivedPrompt = req.Contents[0].Parts[0].Text
		}

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"candidates": [{
				"content": {
					"parts": [{
						"text": "🇮🇪 テスト見出し\n・ニュース1\n---SOURCES---\nhttps://www.rte.ie/article-1\nhttps://www.thejournal.ie/article-2"
					}]
				},
				"groundingMetadata": {
					"groundingChunks": [
						{"web": {"title": "rte.ie", "uri": "https://www.rte.ie/article-1"}}
					]
				}
			}]
		}`))
	}))
	defer apiServer.Close()

	fixedNow := func() time.Time {
		return time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	}

	client := NewClient(
		"test-api-key",
		"gemini-test",
		promptsDir,
		WithBaseURL(apiServer.URL),
		WithHTTPClient(apiServer.Client()),
		WithClock(fixedNow),
	)

	res, err := client.FetchIrelandNewsHeadlines(context.Background(), "ja", 5)
	if err != nil {
		t.Fatalf("FetchIrelandNewsHeadlines() error = %v", err)
	}

	if receivedAPIKey != "test-api-key" {
		t.Errorf("x-goog-api-key = %q, want %q", receivedAPIKey, "test-api-key")
	}
	if receivedPath != "/gemini-test:generateContent" {
		t.Errorf("path = %q, want %q", receivedPath, "/gemini-test:generateContent")
	}
	if receivedPrompt != "Date=2026-11-29 Count=5" {
		t.Errorf("prompt = %q, want %q", receivedPrompt, "Date=2026-11-29 Count=5")
	}
	if res.PostText != "🇮🇪 テスト見出し\n・ニュース1" {
		t.Errorf("PostText = %q", res.PostText)
	}
	if len(res.Sources) != 2 {
		t.Fatalf("len(Sources) = %d, want 2 (%+v)", len(res.Sources), res.Sources)
	}
	if res.Sources[0].Title != "rte.ie" || res.Sources[0].URI != "https://www.rte.ie/article-1" {
		t.Errorf("Sources[0] = %+v", res.Sources[0])
	}
	if res.Sources[1].Title != "thejournal.ie" || res.Sources[1].URI != "https://www.thejournal.ie/article-2" {
		t.Errorf("Sources[1] = %+v", res.Sources[1])
	}
}

func TestFetchIrelandNewsHeadlinesAPIError(t *testing.T) {
	promptsDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(promptsDir, "ireland_news_en.txt"), []byte("Hello {{.Count}}"), 0o600); err != nil {
		t.Fatalf("write prompt: %v", err)
	}

	apiServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"quota exceeded"}}`))
	}))
	defer apiServer.Close()

	client := NewClient("key", "model", promptsDir, WithBaseURL(apiServer.URL), WithHTTPClient(apiServer.Client()))
	_, err := client.FetchIrelandNewsHeadlines(context.Background(), "en", 3)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "429 RESOURCE_EXHAUSTED") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestResolveRedirectURL(t *testing.T) {
	redirectServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "https://www.rte.ie/news/final-article")
		w.WriteHeader(http.StatusFound)
	}))
	defer redirectServer.Close()

	hc := redirectServer.Client()
	hc.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	client := NewClient("key", "model", "", WithRedirectClient(hc))

	nonRedirect := "https://www.rte.ie/direct"
	if got := client.resolveRedirectURL(context.Background(), nonRedirect); got != nonRedirect {
		t.Errorf("non-redirect URL changed: got %q", got)
	}

	redirectURL := redirectServer.URL + "/?ref=" + groundingRedirectPrefix + "abc"
	if got := client.resolveRedirectURL(context.Background(), redirectURL); got != "https://www.rte.ie/news/final-article" {
		t.Errorf("resolved URL = %q, want %q", got, "https://www.rte.ie/news/final-article")
	}
}
