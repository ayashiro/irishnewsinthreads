package threads

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	defaultGraphBaseURL    = "https://graph.threads.net"
	defaultHTTPTimeout     = 30 * time.Second
	defaultRecentPostLimit = 50
	maxResponseBytes       = 4 << 20 // 4 MiB
	maxTopicTagRunes       = 50
	oauthErrorCodeInvalid  = 190
	threadsTimestampLayout = "2006-01-02T15:04:05-0700"
)

var topicTagReplacer = strings.NewReplacer(".", "", "&", "")

// Option configures a Threads API Client.
type Option func(*Client)

// WithBaseURL overrides the Threads Graph API base URL (primarily useful for testing).
func WithBaseURL(rawURL string) Option {
	return func(c *Client) {
		if trimmed := strings.TrimRight(strings.TrimSpace(rawURL), "/"); trimmed != "" {
			c.baseURL = trimmed
		}
	}
}

// WithHTTPClient overrides the HTTP client used for Threads API requests.
func WithHTTPClient(hc *http.Client) Option {
	return func(c *Client) {
		if hc != nil {
			c.httpClient = hc
		}
	}
}

// Client interacts with the official Meta Threads Graph API.
type Client struct {
	userID      string
	accessToken string
	baseURL     string
	httpClient  *http.Client
}

// NewClient creates a new Threads API client.
func NewClient(userID, accessToken string, opts ...Option) *Client {
	c := &Client{
		userID:      userID,
		accessToken: accessToken,
		baseURL:     defaultGraphBaseURL,
		httpClient: &http.Client{
			Timeout: defaultHTTPTimeout,
		},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	return c
}

// CreateContainerRequest holds fields for creating a top-level TEXT container.
type CreateContainerRequest struct {
	Text           string
	TopicTag       string
	LinkAttachment string
}

// ContainerStatus represents the processing status of a Threads media container.
type ContainerStatus struct {
	ID           string `json:"id"`
	Status       string `json:"status"`
	ErrorMessage string `json:"error_message"`
}

// Post represents a published Threads post returned by the user threads endpoint.
type Post struct {
	ID        string
	Text      string
	Timestamp time.Time
}

// Profile represents basic Threads user info from /me.
type Profile struct {
	ID       string `json:"id"`
	Username string `json:"username"`
}

// TokenRefreshResult represents the response from refreshing a long-lived Threads token.
type TokenRefreshResult struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	ExpiresIn   int64  `json:"expires_in"`
}

// APIError is a typed error returned when the Threads Graph API responds with an error status.
type APIError struct {
	StatusCode int
	Code       int
	Subcode    int
	Type       string
	Message    string
	UserMsg    string
}

// Error implements the error interface.
func (e *APIError) Error() string {
	if e.Code != 0 || e.Type != "" {
		detail := e.Message
		if e.UserMsg != "" {
			detail += " / " + e.UserMsg
		}
		return fmt.Sprintf("threads api error (http %d, %d/%d %s): %s",
			e.StatusCode, e.Code, e.Subcode, e.Type, detail)
	}
	return fmt.Sprintf("threads api returned status %d: %s", e.StatusCode, e.Message)
}

// IsAuthError reports whether the error indicates an OAuth authentication failure (code 190 or HTTP 401).
func (e *APIError) IsAuthError() bool {
	return e.Code == oauthErrorCodeInvalid || e.StatusCode == http.StatusUnauthorized
}

// IsRetryable reports whether the error is a transient rate-limit or server error (429 or 5xx).
func (e *APIError) IsRetryable() bool {
	return e.StatusCode == http.StatusTooManyRequests || e.StatusCode >= http.StatusInternalServerError
}

// IsBadRequest reports whether the error is an HTTP 400 error that is not an authentication error.
func (e *APIError) IsBadRequest() bool {
	return e.StatusCode == http.StatusBadRequest && !e.IsAuthError()
}

type apiErrorResponse struct {
	Error *struct {
		Message      string `json:"message"`
		Type         string `json:"type"`
		Code         int    `json:"code"`
		ErrorSubcode int    `json:"error_subcode"`
		UserTitle    string `json:"error_user_title"`
		UserMsg      string `json:"error_user_msg"`
	} `json:"error"`
}

type idResponse struct {
	ID string `json:"id"`
}

// CreateContainer creates a top-level TEXT container via POST /v1.0/{user_id}/threads.
func (c *Client) CreateContainer(ctx context.Context, req CreateContainerRequest) (string, error) {
	if c.userID == "" {
		return "", errors.New("THREADS_USER_ID is not set")
	}
	if c.accessToken == "" {
		return "", errors.New("THREADS_ACCESS_TOKEN is not set")
	}
	if strings.TrimSpace(req.Text) == "" {
		return "", errors.New("post text cannot be empty")
	}

	endpoint := fmt.Sprintf("%s/v1.0/%s/threads", c.baseURL, url.PathEscape(c.userID))
	form := url.Values{}
	form.Set("media_type", "TEXT")
	form.Set("text", req.Text)
	if tag := sanitizeTopicTag(req.TopicTag); tag != "" {
		form.Set("topic_tag", tag)
	}
	if link := strings.TrimSpace(req.LinkAttachment); link != "" {
		form.Set("link_attachment", link)
	}
	form.Set("access_token", c.accessToken)

	body, err := c.doFormPost(ctx, endpoint, form)
	if err != nil {
		return "", fmt.Errorf("create threads container: %w", err)
	}
	return decodeIDResponse(body, "container")
}

// GetContainerStatus reads container status via GET /v1.0/{container_id}?fields=status,error_message.
func (c *Client) GetContainerStatus(ctx context.Context, containerID string) (*ContainerStatus, error) {
	if c.accessToken == "" {
		return nil, errors.New("THREADS_ACCESS_TOKEN is not set")
	}
	if strings.TrimSpace(containerID) == "" {
		return nil, errors.New("container_id cannot be empty")
	}

	params := url.Values{}
	params.Set("fields", "status,error_message")
	params.Set("access_token", c.accessToken)
	endpoint := fmt.Sprintf("%s/v1.0/%s?%s", c.baseURL, url.PathEscape(containerID), params.Encode())

	body, err := c.doGet(ctx, endpoint)
	if err != nil {
		return nil, fmt.Errorf("get threads container status: %w", err)
	}

	var status ContainerStatus
	if err := json.Unmarshal(body, &status); err != nil {
		return nil, fmt.Errorf("decode container status response: %w", err)
	}
	return &status, nil
}

// PublishContainer publishes a finished container via POST /v1.0/{user_id}/threads_publish.
func (c *Client) PublishContainer(ctx context.Context, creationID string) (string, error) {
	if c.userID == "" {
		return "", errors.New("THREADS_USER_ID is not set")
	}
	if c.accessToken == "" {
		return "", errors.New("THREADS_ACCESS_TOKEN is not set")
	}
	if strings.TrimSpace(creationID) == "" {
		return "", errors.New("creation_id cannot be empty")
	}

	endpoint := fmt.Sprintf("%s/v1.0/%s/threads_publish", c.baseURL, url.PathEscape(c.userID))
	form := url.Values{}
	form.Set("creation_id", creationID)
	form.Set("access_token", c.accessToken)

	body, err := c.doFormPost(ctx, endpoint, form)
	if err != nil {
		return "", fmt.Errorf("publish threads container: %w", err)
	}
	return decodeIDResponse(body, "post")
}

// GetRecentPosts fetches recent posts via GET /v1.0/{user_id}/threads?fields=id,text,timestamp&limit=N.
func (c *Client) GetRecentPosts(ctx context.Context, limit int) ([]Post, error) {
	if c.userID == "" {
		return nil, errors.New("THREADS_USER_ID is not set")
	}
	if c.accessToken == "" {
		return nil, errors.New("THREADS_ACCESS_TOKEN is not set")
	}
	if limit <= 0 {
		limit = defaultRecentPostLimit
	}

	params := url.Values{}
	params.Set("fields", "id,text,timestamp")
	params.Set("limit", strconv.Itoa(limit))
	params.Set("access_token", c.accessToken)
	endpoint := fmt.Sprintf("%s/v1.0/%s/threads?%s", c.baseURL, url.PathEscape(c.userID), params.Encode())

	body, err := c.doGet(ctx, endpoint)
	if err != nil {
		return nil, fmt.Errorf("get recent threads posts: %w", err)
	}

	var resp struct {
		Data []struct {
			ID        string `json:"id"`
			Text      string `json:"text"`
			Timestamp string `json:"timestamp"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("decode recent posts response: %w", err)
	}

	posts := make([]Post, 0, len(resp.Data))
	for _, raw := range resp.Data {
		ts, err := parseThreadsTimestamp(raw.Timestamp)
		if err != nil {
			return nil, fmt.Errorf("parse timestamp %q for post %s: %w", raw.Timestamp, raw.ID, err)
		}
		posts = append(posts, Post{
			ID:        raw.ID,
			Text:      raw.Text,
			Timestamp: ts,
		})
	}
	return posts, nil
}

// GetMe fetches the authenticated Threads user's ID and username.
func (c *Client) GetMe(ctx context.Context) (*Profile, error) {
	if c.accessToken == "" {
		return nil, errors.New("THREADS_ACCESS_TOKEN is not set")
	}

	params := url.Values{}
	params.Set("fields", "id,username")
	params.Set("access_token", c.accessToken)
	endpoint := fmt.Sprintf("%s/v1.0/me?%s", c.baseURL, params.Encode())

	body, err := c.doGet(ctx, endpoint)
	if err != nil {
		return nil, fmt.Errorf("get threads profile: %w", err)
	}

	var profile Profile
	if err := json.Unmarshal(body, &profile); err != nil {
		return nil, fmt.Errorf("decode profile response: %w", err)
	}
	return &profile, nil
}

// RefreshLongLivedToken refreshes a valid long-lived Threads access token (valid for 60 days).
// The token must be at least 24 hours old and not yet expired.
func (c *Client) RefreshLongLivedToken(ctx context.Context) (*TokenRefreshResult, error) {
	if c.accessToken == "" {
		return nil, errors.New("THREADS_ACCESS_TOKEN is not set")
	}

	params := url.Values{}
	params.Set("grant_type", "th_refresh_token")
	params.Set("access_token", c.accessToken)
	endpoint := fmt.Sprintf("%s/refresh_access_token?%s", c.baseURL, params.Encode())

	body, err := c.doGet(ctx, endpoint)
	if err != nil {
		return nil, fmt.Errorf("refresh threads token: %w", err)
	}

	var result TokenRefreshResult
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("decode token refresh response: %w", err)
	}
	return &result, nil
}

func decodeIDResponse(body []byte, kind string) (string, error) {
	var res idResponse
	if err := json.Unmarshal(body, &res); err != nil {
		return "", fmt.Errorf("decode %s response: %w", kind, err)
	}
	if res.ID == "" {
		return "", fmt.Errorf("missing %s id in response: %s", kind, string(body))
	}
	return res.ID, nil
}

func parseThreadsTimestamp(raw string) (time.Time, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return time.Time{}, errors.New("empty timestamp")
	}
	if ts, err := time.Parse(threadsTimestampLayout, trimmed); err == nil {
		return ts, nil
	}
	return time.Parse(time.RFC3339, trimmed)
}

func (c *Client) doFormPost(ctx context.Context, endpoint string, form url.Values) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, c.redactError(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return c.execute(req)
}

func (c *Client) doGet(ctx context.Context, endpoint string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, c.redactError(err)
	}
	return c.execute(req)
}

func (c *Client) execute(req *http.Request) ([]byte, error) {
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, c.redactError(err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return nil, c.redactError(err)
	}

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, c.parseAPIError(resp.StatusCode, body)
	}
	return body, nil
}

func (c *Client) parseAPIError(statusCode int, body []byte) error {
	var apiErr apiErrorResponse
	if json.Unmarshal(body, &apiErr) == nil && apiErr.Error != nil {
		return &APIError{
			StatusCode: statusCode,
			Code:       apiErr.Error.Code,
			Subcode:    apiErr.Error.ErrorSubcode,
			Type:       apiErr.Error.Type,
			Message:    c.redactString(apiErr.Error.Message),
			UserMsg:    c.redactString(apiErr.Error.UserMsg),
		}
	}
	return &APIError{
		StatusCode: statusCode,
		Message:    c.redactString(string(body)),
	}
}

// redactError strips the access token from *url.Error URLs while preserving the
// underlying error for errors.Is / errors.As checks (e.g. context.DeadlineExceeded).
func (c *Client) redactError(err error) error {
	if err == nil {
		return nil
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return &url.Error{
			Op:  urlErr.Op,
			URL: c.redactURL(urlErr.URL),
			Err: urlErr.Err,
		}
	}
	return err
}

func (c *Client) redactURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return c.redactString(raw)
	}
	q := u.Query()
	if q.Has("access_token") {
		q.Set("access_token", "REDACTED")
		u.RawQuery = q.Encode()
	}
	return c.redactString(u.String())
}

func (c *Client) redactString(s string) string {
	if c.accessToken == "" {
		return s
	}
	return strings.ReplaceAll(s, c.accessToken, "[REDACTED]")
}

// sanitizeTopicTag enforces Meta Threads topic_tag rules (no #, ., &; max 50 chars).
func sanitizeTopicTag(raw string) string {
	tag := strings.TrimSpace(raw)
	tag = strings.TrimPrefix(tag, "#")
	tag = topicTagReplacer.Replace(tag)
	tag = strings.TrimSpace(tag)
	runes := []rune(tag)
	if len(runes) > maxTopicTagRunes {
		tag = string(runes[:maxTopicTagRunes])
	}
	return tag
}
