// Package firestore reads collected news editions from Cloud Firestore via the REST API v1.
package firestore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultFirestoreHost = "https://firestore.googleapis.com/v1"
	editionsCollection   = "editions"
	metadataTokenURL     = "http://metadata.google.internal/computeMetadata/v1/instance/service-accounts/default/token"
	googleOAuthTokenURL  = "https://oauth2.googleapis.com/token"
)

// ErrNotFound is returned when the requested edition document does not exist.
var ErrNotFound = errors.New("firestore: edition not found")

// Edition matches the Firestore document written by ireland-news-collector at editions/{editionId}.
type Edition struct {
	EditionID   string    `json:"editionId"`
	Status      string    `json:"status"`
	CreatedAt   time.Time `json:"createdAt"`
	WindowStart time.Time `json:"windowStart"`
	WindowEnd   time.Time `json:"windowEnd"`
	Provider    string    `json:"provider"`
	Model       string    `json:"model"`
	Items       []Item    `json:"items"`
}

// Item is one news entry inside an Edition.
type Item struct {
	ID          string    `json:"id"`
	Priority    int64     `json:"priority"`
	Category    string    `json:"category"`
	Source      string    `json:"source"`
	URL         string    `json:"url"`
	URLVerified bool      `json:"urlVerified"`
	Headline    string    `json:"headline"`
	Lead        string    `json:"lead"`
	Detail      string    `json:"detail"`
	ValidUntil  time.Time `json:"validUntil,omitempty"`
}

// EditionID returns the edition ID for t in loc: "YYYY-MM-DD-am" (00:00-11:59),
// "YYYY-MM-DD-noon" (12:00-17:59), or "YYYY-MM-DD-pm" (18:00-23:59), matching ireland-news-collector.
func EditionID(t time.Time, loc *time.Location) string {
	if loc == nil {
		loc = time.UTC
	}
	local := t.In(loc)
	slot := "am"
	switch {
	case local.Hour() >= 18:
		slot = "pm"
	case local.Hour() >= 12:
		slot = "noon"
	}
	return local.Format("2006-01-02") + "-" + slot
}

// EditionSlotStart returns the start time of the edition's slot in loc:
// 00:00 for -am, 12:00 for -noon, and 18:00 for -pm.
func EditionSlotStart(editionID string, loc *time.Location) (time.Time, error) {
	if loc == nil {
		loc = time.UTC
	}
	idx := strings.LastIndex(editionID, "-")
	if idx <= 0 || idx == len(editionID)-1 {
		return time.Time{}, fmt.Errorf("firestore: invalid edition id %q", editionID)
	}
	datePart := editionID[:idx]
	slot := editionID[idx+1:]

	d, err := time.ParseInLocation("2006-01-02", datePart, loc)
	if err != nil {
		return time.Time{}, fmt.Errorf("firestore: invalid edition date in %q: %w", editionID, err)
	}

	var hour int
	switch slot {
	case "am":
		hour = 0
	case "noon":
		hour = 12
	case "pm":
		hour = 18
	default:
		return time.Time{}, fmt.Errorf("firestore: unknown edition slot %q in %q", slot, editionID)
	}
	return time.Date(d.Year(), d.Month(), d.Day(), hour, 0, 0, 0, loc), nil
}

// Option configures a Client.
type Option func(*Client)

// WithEndpoint overrides the Firestore API host (for tests).
func WithEndpoint(host string) Option {
	return func(c *Client) {
		c.baseURL = strings.TrimRight(host, "/") + c.baseURL[len(defaultFirestoreHost):]
	}
}

// WithStaticToken uses a fixed OAuth2 bearer token (for tests).
func WithStaticToken(tok string) Option {
	return func(c *Client) {
		c.tokens = staticToken(tok)
	}
}

// WithHTTPClient overrides the HTTP client used for Firestore API requests.
func WithHTTPClient(hc *http.Client) Option {
	return func(c *Client) {
		if hc != nil {
			c.httpClient = hc
		}
	}
}

// Client reads editions from Cloud Firestore using plain net/http.
type Client struct {
	baseURL    string
	httpClient *http.Client
	tokens     tokenSource
}

// NewClient constructs a Firestore client for projectID and databaseID.
// Credentials are resolved in order:
//  1. FIRESTORE_ACCESS_TOKEN environment variable
//  2. Local Application Default Credentials (~/.config/gcloud/application_default_credentials.json)
//  3. GCP metadata server (Cloud Run)
func NewClient(projectID, databaseID string, opts ...Option) *Client {
	c := &Client{
		baseURL: fmt.Sprintf("%s/projects/%s/databases/%s/documents",
			defaultFirestoreHost, url.PathEscape(projectID), url.PathEscape(databaseID)),
		httpClient: &http.Client{Timeout: 20 * time.Second},
	}
	if tok := strings.TrimSpace(os.Getenv("FIRESTORE_ACCESS_TOKEN")); tok != "" {
		c.tokens = staticToken(tok)
	} else if adc, ok := loadADC(); ok {
		c.tokens = &adcToken{
			client:       &http.Client{Timeout: 10 * time.Second},
			tokenURL:     googleOAuthTokenURL,
			clientID:     adc.ClientID,
			clientSecret: adc.ClientSecret,
			refreshToken: adc.RefreshToken,
		}
	} else {
		c.tokens = &metadataToken{
			client:   &http.Client{Timeout: 10 * time.Second},
			tokenURL: metadataTokenURL,
		}
	}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	return c
}

// GetEdition fetches editions/{editionID} from Firestore.
// Returns ErrNotFound if the document does not exist.
func (c *Client) GetEdition(ctx context.Context, editionID string) (*Edition, error) {
	tok, err := c.tokens.Token(ctx)
	if err != nil {
		return nil, fmt.Errorf("firestore: get access token: %w", err)
	}
	endpoint := c.baseURL + "/" + editionsCollection + "/" + url.PathEscape(editionID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("firestore: create request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+tok)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("firestore: get edition %s: %w", editionID, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 10<<20))
	if err != nil {
		return nil, fmt.Errorf("firestore: read response: %w", err)
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, ErrNotFound
	}
	if resp.StatusCode != http.StatusOK {
		msg := string(body)
		if len(msg) > 500 {
			msg = msg[:500] + "..."
		}
		return nil, fmt.Errorf("firestore: get edition %s: status %d: %s", editionID, resp.StatusCode, msg)
	}

	var doc struct {
		Fields map[string]value `json:"fields"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, fmt.Errorf("firestore: decode edition %s: %w", editionID, err)
	}
	ed, err := decodeEdition(doc.Fields)
	if err != nil {
		return nil, fmt.Errorf("firestore: decode fields for %s: %w", editionID, err)
	}
	if ed.EditionID == "" {
		ed.EditionID = editionID
	}
	return &ed, nil
}

// --- Firestore REST value decoder ---

type value struct {
	StringValue    *string     `json:"stringValue,omitempty"`
	IntegerValue   *string     `json:"integerValue,omitempty"`
	BooleanValue   *bool       `json:"booleanValue,omitempty"`
	TimestampValue *string     `json:"timestampValue,omitempty"`
	ArrayValue     *arrayValue `json:"arrayValue,omitempty"`
	MapValue       *mapValue   `json:"mapValue,omitempty"`
	NullValue      *string     `json:"nullValue,omitempty"`
}

type arrayValue struct {
	Values []value `json:"values,omitempty"`
}

type mapValue struct {
	Fields map[string]value `json:"fields,omitempty"`
}

func decodeEdition(fields map[string]value) (Edition, error) {
	var e Edition
	var err error
	d := decoder{f: fields, err: &err}
	e.EditionID = d.str("editionId")
	e.Status = d.str("status")
	e.CreatedAt = d.time("createdAt")
	e.WindowStart = d.time("windowStart")
	e.WindowEnd = d.time("windowEnd")
	e.Provider = d.str("provider")
	e.Model = d.str("model")
	for i, v := range d.arr("items") {
		if v.MapValue == nil {
			return e, fmt.Errorf("items[%d] is not a map", i)
		}
		id := decoder{f: v.MapValue.Fields, err: &err}
		e.Items = append(e.Items, Item{
			ID:          id.str("id"),
			Priority:    id.int("priority"),
			Category:    id.str("category"),
			Source:      id.str("source"),
			URL:         id.str("url"),
			URLVerified: id.bool("urlVerified"),
			Headline:    id.str("headline"),
			Lead:        id.str("lead"),
			Detail:      id.str("detail"),
			ValidUntil:  id.time("validUntil"),
		})
	}
	return e, err
}

type decoder struct {
	f   map[string]value
	err *error
}

func (d decoder) fail(key, want string) {
	if *d.err == nil {
		*d.err = fmt.Errorf("field %q is not a %s", key, want)
	}
}

func (d decoder) str(k string) string {
	v, ok := d.f[k]
	if !ok || v.NullValue != nil {
		return ""
	}
	if v.StringValue == nil {
		d.fail(k, "string")
		return ""
	}
	return *v.StringValue
}

func (d decoder) int(k string) int64 {
	v, ok := d.f[k]
	if !ok || v.NullValue != nil {
		return 0
	}
	if v.IntegerValue == nil {
		d.fail(k, "integer")
		return 0
	}
	n, err := strconv.ParseInt(*v.IntegerValue, 10, 64)
	if err != nil {
		d.fail(k, "integer")
	}
	return n
}

func (d decoder) bool(k string) bool {
	v, ok := d.f[k]
	if !ok || v.NullValue != nil {
		return false
	}
	if v.BooleanValue == nil {
		d.fail(k, "boolean")
		return false
	}
	return *v.BooleanValue
}

func (d decoder) time(k string) time.Time {
	v, ok := d.f[k]
	if !ok || v.NullValue != nil {
		return time.Time{}
	}
	if v.TimestampValue == nil {
		d.fail(k, "timestamp")
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339Nano, *v.TimestampValue)
	if err != nil {
		d.fail(k, "timestamp")
	}
	return t
}

func (d decoder) arr(k string) []value {
	v, ok := d.f[k]
	if !ok || v.NullValue != nil {
		return nil
	}
	if v.ArrayValue == nil {
		d.fail(k, "array")
		return nil
	}
	return v.ArrayValue.Values
}

// --- Credentials ---

type tokenSource interface {
	Token(ctx context.Context) (string, error)
}

type staticToken string

func (s staticToken) Token(context.Context) (string, error) { return string(s), nil }

type adcFile struct {
	Type         string `json:"type"`
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
	RefreshToken string `json:"refresh_token"`
}

func loadADC() (adcFile, bool) {
	path := strings.TrimSpace(os.Getenv("GOOGLE_APPLICATION_CREDENTIALS"))
	if path == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return adcFile{}, false
		}
		path = filepath.Join(home, ".config", "gcloud", "application_default_credentials.json")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return adcFile{}, false
	}
	var adc adcFile
	if err := json.Unmarshal(b, &adc); err != nil {
		return adcFile{}, false
	}
	if adc.Type != "authorized_user" || adc.ClientID == "" || adc.RefreshToken == "" {
		return adcFile{}, false
	}
	return adc, true
}

type adcToken struct {
	client       *http.Client
	tokenURL     string
	clientID     string
	clientSecret string
	refreshToken string
	mu           sync.Mutex
	tok          string
	exp          time.Time
}

func (a *adcToken) Token(ctx context.Context) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.tok != "" && time.Now().Before(a.exp.Add(-time.Minute)) {
		return a.tok, nil
	}
	form := url.Values{
		"client_id":     {a.clientID},
		"client_secret": {a.clientSecret},
		"refresh_token": {a.refreshToken},
		"grant_type":    {"refresh_token"},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := a.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("adc token refresh: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, readErr := io.ReadAll(io.LimitReader(resp.Body, 512))
		if readErr != nil {
			return "", fmt.Errorf("adc token refresh: status %d (read error: %w)", resp.StatusCode, readErr)
		}
		return "", fmt.Errorf("adc token refresh: status %d: %s", resp.StatusCode, b)
	}
	var t struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&t); err != nil {
		return "", err
	}
	if t.AccessToken == "" {
		return "", errors.New("adc token refresh: empty token")
	}
	a.tok = t.AccessToken
	a.exp = time.Now().Add(time.Duration(t.ExpiresIn) * time.Second)
	return a.tok, nil
}

type metadataToken struct {
	client   *http.Client
	tokenURL string
	mu       sync.Mutex
	tok      string
	exp      time.Time
}

func (m *metadataToken) Token(ctx context.Context) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.tok != "" && time.Now().Before(m.exp.Add(-time.Minute)) {
		return m.tok, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.tokenURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Metadata-Flavor", "Google")
	resp, err := m.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("metadata server (set FIRESTORE_ACCESS_TOKEN or run gcloud auth application-default login locally): %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, readErr := io.ReadAll(io.LimitReader(resp.Body, 512))
		if readErr != nil {
			return "", fmt.Errorf("metadata server: status %d (read error: %w)", resp.StatusCode, readErr)
		}
		return "", fmt.Errorf("metadata server: status %d: %s", resp.StatusCode, b)
	}
	var t struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&t); err != nil {
		return "", err
	}
	if t.AccessToken == "" {
		return "", errors.New("metadata server: empty token")
	}
	m.tok = t.AccessToken
	m.exp = time.Now().Add(time.Duration(t.ExpiresIn) * time.Second)
	return m.tok, nil
}
