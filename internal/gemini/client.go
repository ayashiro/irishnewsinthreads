package gemini

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"text/template"
	"time"
	"unicode/utf8"
)

const (
	defaultBaseURL          = "https://generativelanguage.googleapis.com/v1beta/models"
	defaultPromptsDir       = "prompts"
	defaultNewsCount        = 5
	defaultHTTPTimeout      = 150 * time.Second
	defaultRedirectTimeout  = 5 * time.Second
	maxResponseBytes        = 10 << 20 // 10 MiB
	maxThreadsPostRunes     = 500
	sourcesSeparator        = "---SOURCES---"
	groundingRedirectPrefix = "vertexaisearch.cloud.google.com/grounding-api-redirect/"
)

// Source represents a web grounding source returned by Gemini Google Search grounding.
type Source struct {
	Title string `json:"title"`
	URI   string `json:"uri"`
}

// NewsResult contains the generated Threads post text and its web sources.
type NewsResult struct {
	PostText string   `json:"post_text"`
	Sources  []Source `json:"sources,omitempty"`
}

// Option configures a Client instance.
type Option func(*Client)

// WithBaseURL overrides the Gemini API base URL (primarily useful for testing).
func WithBaseURL(rawURL string) Option {
	return func(c *Client) {
		if trimmed := strings.TrimRight(strings.TrimSpace(rawURL), "/"); trimmed != "" {
			c.baseURL = trimmed
		}
	}
}

// WithHTTPClient overrides the HTTP client used for Gemini API requests.
func WithHTTPClient(hc *http.Client) Option {
	return func(c *Client) {
		if hc != nil {
			c.httpClient = hc
		}
	}
}

// WithRedirectClient overrides the HTTP client used to resolve grounding redirect URLs.
func WithRedirectClient(hc *http.Client) Option {
	return func(c *Client) {
		if hc != nil {
			c.redirectClient = hc
		}
	}
}

// WithClock overrides the clock function used to render the prompt date.
func WithClock(now func() time.Time) Option {
	return func(c *Client) {
		if now != nil {
			c.now = now
		}
	}
}

// Client calls the Gemini REST API with Google Search grounding enabled.
type Client struct {
	apiKey         string
	model          string
	promptsDir     string
	baseURL        string
	httpClient     *http.Client
	redirectClient *http.Client
	now            func() time.Time
}

// NewClient creates a new Gemini REST API client.
func NewClient(apiKey, model, promptsDir string, opts ...Option) *Client {
	if strings.TrimSpace(promptsDir) == "" {
		promptsDir = defaultPromptsDir
	}
	c := &Client{
		apiKey:     apiKey,
		model:      model,
		promptsDir: promptsDir,
		baseURL:    defaultBaseURL,
		httpClient: &http.Client{
			Timeout: defaultHTTPTimeout,
		},
		redirectClient: &http.Client{
			Timeout: defaultRedirectTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		now: time.Now,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	return c
}

type generateRequest struct {
	Contents []content `json:"contents"`
	Tools    []tool    `json:"tools,omitempty"`
}

type content struct {
	Parts []part `json:"parts"`
}

type part struct {
	Text string `json:"text"`
}

type googleSearchTool struct{}

type tool struct {
	GoogleSearch *googleSearchTool `json:"google_search,omitempty"`
}

type groundingChunk struct {
	Web *struct {
		URI   string `json:"uri"`
		Title string `json:"title"`
	} `json:"web"`
}

type generateResponse struct {
	Candidates []struct {
		Content struct {
			Parts []struct {
				Text string `json:"text"`
			} `json:"parts"`
		} `json:"content"`
		GroundingMetadata struct {
			GroundingChunks []groundingChunk `json:"groundingChunks"`
		} `json:"groundingMetadata"`
	} `json:"candidates"`
	Error *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Status  string `json:"status"`
	} `json:"error"`
}

type promptData struct {
	Date  string
	Count int
}

// FetchIrelandNewsHeadlines uses Gemini with Google Search grounding to retrieve
// today's Ireland daily-life news formatted for a Threads text post (<= 500 chars).
func (c *Client) FetchIrelandNewsHeadlines(ctx context.Context, language string, count int) (*NewsResult, error) {
	if c.apiKey == "" {
		return nil, errors.New("GEMINI_API_KEY is not set")
	}
	if count <= 0 {
		count = defaultNewsCount
	}

	prompt, err := c.renderPrompt(language, count)
	if err != nil {
		return nil, err
	}

	parsed, err := c.callGenerateContent(ctx, prompt)
	if err != nil {
		return nil, err
	}

	rawText, err := extractResponseText(parsed)
	if err != nil {
		return nil, err
	}

	postBody, promptURLs := splitBodyAndSources(rawText)
	if postBody == "" {
		return nil, errors.New("gemini returned empty post body")
	}

	chunks := parsed.Candidates[0].GroundingMetadata.GroundingChunks
	sources := c.collectSources(ctx, chunks, promptURLs)

	return &NewsResult{
		PostText: truncateRunes(postBody, maxThreadsPostRunes),
		Sources:  sources,
	}, nil
}

func (c *Client) callGenerateContent(ctx context.Context, prompt string) (*generateResponse, error) {
	reqPayload := generateRequest{
		Contents: []content{
			{Parts: []part{{Text: prompt}}},
		},
		Tools: []tool{
			{GoogleSearch: &googleSearchTool{}},
		},
	}

	body, err := json.Marshal(reqPayload)
	if err != nil {
		return nil, fmt.Errorf("marshal gemini request: %w", err)
	}

	endpoint := fmt.Sprintf("%s/%s:generateContent", c.baseURL, url.PathEscape(c.model))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create gemini request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", c.apiKey)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("call gemini api: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("read gemini response: %w", err)
	}

	var parsed generateResponse
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return nil, fmt.Errorf("decode gemini response (status %d): %w", resp.StatusCode, err)
	}
	if parsed.Error != nil {
		return nil, fmt.Errorf("gemini api error (%d %s): %s", parsed.Error.Code, parsed.Error.Status, parsed.Error.Message)
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, fmt.Errorf("gemini api returned status %d: %s", resp.StatusCode, string(respBody))
	}
	return &parsed, nil
}

func extractResponseText(parsed *generateResponse) (string, error) {
	if len(parsed.Candidates) == 0 {
		return "", errors.New("gemini returned no candidates")
	}
	var sb strings.Builder
	for _, p := range parsed.Candidates[0].Content.Parts {
		sb.WriteString(p.Text)
	}
	rawText := strings.TrimSpace(sb.String())
	if rawText == "" {
		return "", errors.New("gemini returned empty text")
	}
	return rawText, nil
}

func (c *Client) collectSources(ctx context.Context, chunks []groundingChunk, promptURLs []string) []Source {
	var sources []Source
	seen := make(map[string]struct{})

	addSource := func(title, rawURI string) {
		resolvedURI := c.resolveRedirectURL(ctx, rawURI)
		if _, ok := seen[resolvedURI]; ok {
			return
		}
		seen[resolvedURI] = struct{}{}
		sources = append(sources, Source{
			Title: title,
			URI:   resolvedURI,
		})
	}

	// 1. Prefer verified Google Search grounding chunks first.
	for _, chunk := range chunks {
		if chunk.Web == nil || chunk.Web.URI == "" {
			continue
		}
		addSource(chunk.Web.Title, chunk.Web.URI)
	}

	// 2. Supplement / fallback with URLs explicitly returned after ---SOURCES---.
	for _, rawURI := range promptURLs {
		resolvedURI := c.resolveRedirectURL(ctx, rawURI)
		if _, ok := seen[resolvedURI]; ok {
			continue
		}
		seen[resolvedURI] = struct{}{}
		sources = append(sources, Source{
			Title: extractHostname(resolvedURI),
			URI:   resolvedURI,
		})
	}

	return sources
}

func extractHostname(rawURI string) string {
	u, err := url.Parse(rawURI)
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
}

// splitBodyAndSources separates the Threads post body from URLs listed after "---SOURCES---".
func splitBodyAndSources(raw string) (string, []string) {
	idx := strings.Index(raw, sourcesSeparator)
	if idx < 0 {
		return strings.TrimSpace(raw), nil
	}

	body := strings.TrimSpace(raw[:idx])
	tail := raw[idx+len(sourcesSeparator):]

	var urls []string
	for _, line := range strings.Split(tail, "\n") {
		if candidate, ok := extractURLFromLine(line); ok {
			urls = append(urls, candidate)
		}
	}
	return body, urls
}

func extractURLFromLine(line string) (string, bool) {
	line = strings.TrimSpace(line)
	line = strings.TrimLeft(line, "-・*• ")
	line = strings.TrimSpace(line)
	if line == "" {
		return "", false
	}

	start := strings.Index(line, "https://")
	if start < 0 {
		start = strings.Index(line, "http://")
	}
	if start < 0 {
		return "", false
	}

	candidate := line[start:]
	if fields := strings.Fields(candidate); len(fields) > 0 {
		candidate = strings.TrimRight(fields[0], ".,)>]\"'")
	}
	u, err := url.Parse(candidate)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return "", false
	}
	return candidate, true
}

// resolveRedirectURL resolves Gemini grounding redirect URLs to the actual article URL.
func (c *Client) resolveRedirectURL(ctx context.Context, rawURL string) string {
	if !strings.Contains(rawURL, groundingRedirectPrefix) {
		return rawURL
	}
	resolveCtx, cancel := context.WithTimeout(ctx, defaultRedirectTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(resolveCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return rawURL
	}
	resp, err := c.redirectClient.Do(req)
	if err != nil {
		return rawURL
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()

	if loc := strings.TrimSpace(resp.Header.Get("Location")); loc != "" {
		return loc
	}
	return rawURL
}

func (c *Client) renderPrompt(language string, count int) (string, error) {
	lang := "ja"
	if strings.EqualFold(strings.TrimSpace(language), "en") {
		lang = "en"
	}

	filename := fmt.Sprintf("ireland_news_%s.txt", lang)
	path := filepath.Join(c.promptsDir, filename)

	raw, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read prompt file %s: %w", path, err)
	}

	tmpl, err := template.New(filename).Parse(string(raw))
	if err != nil {
		return "", fmt.Errorf("parse prompt template %s: %w", path, err)
	}

	var buf bytes.Buffer
	data := promptData{
		Date:  c.now().UTC().Format("2006-01-02"),
		Count: count,
	}
	if err := tmpl.Execute(&buf, data); err != nil {
		return "", fmt.Errorf("execute prompt template %s: %w", path, err)
	}

	return strings.TrimSpace(buf.String()), nil
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	if maxRunes == 1 {
		return string(runes[:1])
	}
	return string(runes[:maxRunes-1]) + "…"
}
