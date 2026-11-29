package threads

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	defaultGraphBaseURL = "https://graph.threads.net"
	defaultHTTPTimeout  = 30 * time.Second
	defaultPublishWait  = 3 * time.Second
	maxResponseBytes    = 4 << 20 // 4 MiB
	maxTopicTagRunes    = 50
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

// WithPublishWait overrides the delay between container creation and publishing.
func WithPublishWait(d time.Duration) Option {
	return func(c *Client) {
		if d >= 0 {
			c.publishWait = d
		}
	}
}

// Client interacts with the official Meta Threads Graph API.
type Client struct {
	userID      string
	accessToken string
	baseURL     string
	publishWait time.Duration
	httpClient  *http.Client
}

// NewClient creates a new Threads API client.
func NewClient(userID, accessToken string, opts ...Option) *Client {
	c := &Client{
		userID:      userID,
		accessToken: accessToken,
		baseURL:     defaultGraphBaseURL,
		publishWait: defaultPublishWait,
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

// PublishResult holds IDs returned by the 2-step Threads publish workflow.
type PublishResult struct {
	ContainerID string `json:"container_id"`
	PostID      string `json:"post_id"`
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

// PublishTextPost performs the 2-step Meta Threads API publishing flow:
// 1. Create a TEXT media container (POST /v1.0/{user_id}/threads) with optional topic_tag
// 2. Wait briefly, then publish it (POST /v1.0/{user_id}/threads_publish)
func (c *Client) PublishTextPost(ctx context.Context, text, topicTag string) (*PublishResult, error) {
	return c.publishText(ctx, text, "", topicTag)
}

// PublishReplyPost publishes a TEXT reply attached to replyToID.
func (c *Client) PublishReplyPost(ctx context.Context, replyToID, text string) (*PublishResult, error) {
	if strings.TrimSpace(replyToID) == "" {
		return nil, errors.New("reply_to_id cannot be empty")
	}
	return c.publishText(ctx, text, replyToID, "")
}

func (c *Client) publishText(ctx context.Context, text, replyToID, topicTag string) (*PublishResult, error) {
	if c.userID == "" {
		return nil, errors.New("THREADS_USER_ID is not set")
	}
	if c.accessToken == "" {
		return nil, errors.New("THREADS_ACCESS_TOKEN is not set")
	}
	if strings.TrimSpace(text) == "" {
		return nil, errors.New("post text cannot be empty")
	}

	containerID, err := c.createTextContainer(ctx, text, replyToID, topicTag)
	if err != nil {
		return nil, err
	}

	// Meta recommends waiting a few seconds after container creation before publishing.
	if err := waitContext(ctx, c.publishWait); err != nil {
		return nil, err
	}

	postID, err := c.publishContainer(ctx, containerID)
	if err != nil {
		return nil, err
	}

	return &PublishResult{
		ContainerID: containerID,
		PostID:      postID,
	}, nil
}

func (c *Client) createTextContainer(ctx context.Context, text, replyToID, topicTag string) (string, error) {
	endpoint := fmt.Sprintf("%s/v1.0/%s/threads", c.baseURL, url.PathEscape(c.userID))
	form := url.Values{}
	form.Set("media_type", "TEXT")
	form.Set("text", text)
	if strings.TrimSpace(replyToID) != "" {
		form.Set("reply_to_id", replyToID)
	}
	if tag := sanitizeTopicTag(topicTag); tag != "" {
		form.Set("topic_tag", tag)
	}
	form.Set("access_token", c.accessToken)

	body, err := c.doFormPost(ctx, endpoint, form)
	if err != nil {
		return "", fmt.Errorf("create threads container: %w", err)
	}
	return decodeIDResponse(body, "container")
}

func (c *Client) publishContainer(ctx context.Context, creationID string) (string, error) {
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

func (c *Client) doFormPost(ctx context.Context, endpoint string, form url.Values) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return c.execute(req)
}

func (c *Client) doGet(ctx context.Context, endpoint string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	return c.execute(req)
}

func (c *Client) execute(req *http.Request) ([]byte, error) {
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return nil, err
	}

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, parseAPIError(resp.StatusCode, body)
	}
	return body, nil
}

func parseAPIError(statusCode int, body []byte) error {
	var apiErr apiErrorResponse
	if json.Unmarshal(body, &apiErr) == nil && apiErr.Error != nil {
		detail := apiErr.Error.Message
		if apiErr.Error.UserMsg != "" {
			detail += " / " + apiErr.Error.UserMsg
		}
		return fmt.Errorf(
			"threads api error (%d/%d %s): %s",
			apiErr.Error.Code,
			apiErr.Error.ErrorSubcode,
			apiErr.Error.Type,
			detail,
		)
	}
	return fmt.Errorf("threads api returned status %d: %s", statusCode, string(body))
}

func waitContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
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
