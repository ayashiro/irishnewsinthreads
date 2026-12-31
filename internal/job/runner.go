package job

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"
	"time"

	"threads-news/internal/config"
	"threads-news/internal/firestore"
	"threads-news/internal/post"
	"threads-news/internal/threads"
)

const (
	recentPostsLimit          = 50
	defaultMaxAttempts        = 3
	defaultInitialStatusDelay = 3 * time.Second
	defaultStatusPollInterval = 5 * time.Second
	defaultStatusPollTimeout  = 30 * time.Second
	defaultBetweenPostsDelay  = 5 * time.Second
	defaultRetryDelay         = 2 * time.Second

	LinkModeAttached = "attached"
	LinkModeInText   = "in_text"
	LinkModeNone     = "none"
)

// EditionReader reads a news edition from Firestore.
type EditionReader interface {
	GetEdition(ctx context.Context, editionID string) (*firestore.Edition, error)
}

// ThreadsClient interacts with the Meta Threads Graph API.
type ThreadsClient interface {
	GetRecentPosts(ctx context.Context, limit int) ([]threads.Post, error)
	CreateContainer(ctx context.Context, req threads.CreateContainerRequest) (string, error)
	GetContainerStatus(ctx context.Context, containerID string) (*threads.ContainerStatus, error)
	PublishContainer(ctx context.Context, creationID string) (string, error)
}

// PostResult describes a single prepared or published post.
type PostResult struct {
	ItemID      string `json:"item_id"`
	Headline    string `json:"headline"`
	Text        string `json:"text"`
	CharCount   int    `json:"char_count"`
	Link        string `json:"link,omitempty"`
	LinkMode    string `json:"link_mode"`
	ContainerID string `json:"container_id,omitempty"`
	PostID      string `json:"post_id,omitempty"`
	Error       string `json:"error,omitempty"`
}

// Output captures the structured result of a job execution.
type Output struct {
	EditionID     string       `json:"edition_id"`
	DryRun        bool         `json:"dry_run"`
	TopicTag      string       `json:"topic_tag"`
	ItemsRead     int          `json:"items_read"`
	Expired       int          `json:"expired"`
	AlreadyPosted int          `json:"already_posted"`
	Published     int          `json:"published"`
	Failed        int          `json:"failed"`
	Posts         []PostResult `json:"posts,omitempty"`
}

// Option configures a Runner.
type Option func(*Runner)

// WithLogger sets the structured logger used by the Runner.
func WithLogger(logger *slog.Logger) Option {
	return func(r *Runner) {
		if logger != nil {
			r.logger = logger
		}
	}
}

// WithNowFunc overrides the current time function (for tests).
func WithNowFunc(fn func() time.Time) Option {
	return func(r *Runner) {
		if fn != nil {
			r.now = fn
		}
	}
}

// WithSleepFunc overrides the sleep function used for delays and retries (for tests).
func WithSleepFunc(fn func(context.Context, time.Duration) error) Option {
	return func(r *Runner) {
		if fn != nil {
			r.sleep = fn
		}
	}
}

// Runner orchestrates reading an edition from Firestore and publishing items to Threads.
type Runner struct {
	editions           EditionReader
	threads            ThreadsClient
	logger             *slog.Logger
	now                func() time.Time
	sleep              func(context.Context, time.Duration) error
	maxAttempts        int
	initialStatusDelay time.Duration
	statusPollInterval time.Duration
	statusPollTimeout  time.Duration
	betweenPostsDelay  time.Duration
	retryDelay         time.Duration
}

// NewRunner constructs a new Runner with default timing and logging settings.
func NewRunner(editions EditionReader, threadsClient ThreadsClient, opts ...Option) *Runner {
	r := &Runner{
		editions:           editions,
		threads:            threadsClient,
		logger:             slog.New(slog.NewTextHandler(io.Discard, nil)),
		now:                time.Now,
		sleep:              sleepWithContext,
		maxAttempts:        defaultMaxAttempts,
		initialStatusDelay: defaultInitialStatusDelay,
		statusPollInterval: defaultStatusPollInterval,
		statusPollTimeout:  defaultStatusPollTimeout,
		betweenPostsDelay:  defaultBetweenPostsDelay,
		retryDelay:         defaultRetryDelay,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(r)
		}
	}
	return r
}

type candidate struct {
	item firestore.Item
	text string
	link string
}

// Run executes the end-to-end Firestore read, filtering, deduplication, and Threads publish workflow.
func (r *Runner) Run(ctx context.Context, cfg config.Config) (*Output, error) {
	if r.editions == nil {
		return nil, errors.New("edition reader is not configured")
	}

	loc, err := time.LoadLocation(cfg.Timezone)
	if err != nil {
		return nil, fmt.Errorf("load timezone %q: %w", cfg.Timezone, err)
	}

	now := r.now()
	editionID := strings.TrimSpace(cfg.EditionID)
	if editionID == "" {
		editionID = firestore.EditionID(now, loc)
	}

	r.logger.Info("starting Ireland news Threads job",
		"edition_id", editionID,
		"timezone", cfg.Timezone,
		"news_count", cfg.NewsCount,
		"dry_run", cfg.DryRun,
	)

	ed, err := r.editions.GetEdition(ctx, editionID)
	if err != nil {
		return nil, fmt.Errorf("read edition %s: %w", editionID, err)
	}

	out := &Output{
		EditionID: editionID,
		DryRun:    cfg.DryRun,
		TopicTag:  cfg.ThreadsTopicTag,
		ItemsRead: len(ed.Items),
	}

	if strings.EqualFold(strings.TrimSpace(ed.Status), "empty") || len(ed.Items) == 0 {
		r.logSummary(out)
		return out, nil
	}

	candidates, expired := selectCandidates(ed.Items, now, cfg.NewsCount)
	out.Expired = expired

	if cfg.DryRun {
		for _, c := range candidates {
			mode := LinkModeNone
			if c.link != "" {
				mode = LinkModeAttached
			}
			pr := PostResult{
				ItemID:    c.item.ID,
				Headline:  c.item.Headline,
				Text:      c.text,
				CharCount: post.CharCount(c.text),
				Link:      c.link,
				LinkMode:  mode,
			}
			out.Posts = append(out.Posts, pr)
			r.logger.Info("dry run post",
				"item_id", pr.ItemID,
				"char_count", pr.CharCount,
				"link", pr.Link,
				"text", pr.Text,
			)
		}
		r.logSummary(out)
		return out, nil
	}

	if len(candidates) == 0 {
		r.logSummary(out)
		return out, nil
	}

	if r.threads == nil {
		return nil, errors.New("threads client is not configured")
	}

	slotStart, err := firestore.EditionSlotStart(editionID, loc)
	if err != nil {
		return nil, fmt.Errorf("compute slot start for %s: %w", editionID, err)
	}

	recentPosts, err := r.threads.GetRecentPosts(ctx, recentPostsLimit)
	if err != nil {
		return nil, fmt.Errorf("read recent threads posts: %w", err)
	}

	postedHeadlines := make(map[string]struct{}, len(recentPosts))
	for _, p := range recentPosts {
		if !p.Timestamp.Before(slotStart) {
			if first := post.FirstLine(p.Text); first != "" {
				postedHeadlines[first] = struct{}{}
			}
		}
	}

	toPublish := make([]candidate, 0, len(candidates))
	for _, c := range candidates {
		if _, exists := postedHeadlines[post.HeadlineLine(c.item.Headline)]; exists {
			out.AlreadyPosted++
			continue
		}
		toPublish = append(toPublish, c)
	}

	var authErr error
	for i, c := range toPublish {
		pr, err := r.publishCandidate(ctx, c, cfg.ThreadsTopicTag)
		out.Posts = append(out.Posts, pr)
		if err != nil {
			out.Failed++
			r.logger.Error("failed to publish item to Threads",
				"item_id", c.item.ID,
				"error", err,
			)
			if isAuthError(err) {
				authErr = err
				break
			}
		} else {
			out.Published++
			r.logger.Info("published item to Threads",
				"item_id", pr.ItemID,
				"post_id", pr.PostID,
				"link_mode", pr.LinkMode,
			)
		}

		if i < len(toPublish)-1 {
			if sleepErr := r.sleep(ctx, r.betweenPostsDelay); sleepErr != nil {
				r.logSummary(out)
				return out, fmt.Errorf("context cancelled between posts: %w", sleepErr)
			}
		}
	}

	r.logSummary(out)
	if authErr != nil {
		return out, fmt.Errorf("threads authentication failed: %w", authErr)
	}
	if out.Failed > 0 {
		return out, fmt.Errorf("failed to publish %d of %d items for edition %s", out.Failed, len(toPublish), editionID)
	}
	return out, nil
}

func selectCandidates(items []firestore.Item, now time.Time, limit int) ([]candidate, int) {
	candidates := make([]candidate, 0, limit)
	expired := 0
	for _, item := range items {
		if !item.ValidUntil.IsZero() && !item.ValidUntil.After(now) {
			expired++
			continue
		}
		text, ok := post.Format(item)
		if !ok {
			continue
		}
		candidates = append(candidates, candidate{
			item: item,
			text: text,
			link: post.VerifiedURL(item),
		})
		if limit > 0 && len(candidates) >= limit {
			break
		}
	}
	return candidates, expired
}

func (r *Runner) publishCandidate(ctx context.Context, c candidate, topicTag string) (PostResult, error) {
	pr := PostResult{
		ItemID:    c.item.ID,
		Headline:  c.item.Headline,
		Text:      c.text,
		CharCount: post.CharCount(c.text),
		Link:      c.link,
		LinkMode:  LinkModeNone,
	}

	containerID, finalText, linkMode, err := r.createContainerWithLinkFallback(ctx, c, topicTag)
	if err != nil {
		pr.Error = err.Error()
		return pr, err
	}
	pr.ContainerID = containerID
	pr.Text = finalText
	pr.CharCount = post.CharCount(finalText)
	pr.LinkMode = linkMode
	if linkMode == LinkModeNone {
		pr.Link = ""
	}

	alreadyPublished, err := r.waitContainerFinished(ctx, containerID)
	if err != nil {
		pr.Error = err.Error()
		return pr, err
	}
	if alreadyPublished {
		return pr, nil
	}

	postID, err := r.publishContainerWithRetry(ctx, containerID)
	if err != nil {
		pr.Error = err.Error()
		return pr, err
	}
	pr.PostID = postID
	return pr, nil
}

func (r *Runner) createContainerWithLinkFallback(ctx context.Context, c candidate, topicTag string) (string, string, string, error) {
	if c.link != "" {
		id, err := r.createContainerWithRetry(ctx, threads.CreateContainerRequest{
			Text:           c.text,
			TopicTag:       topicTag,
			LinkAttachment: c.link,
		})
		if err == nil {
			return id, c.text, LinkModeAttached, nil
		}
		if isAuthError(err) || !isBadRequest(err) {
			return "", c.text, LinkModeAttached, err
		}

		if textWithURL, ok := post.AppendURL(c.text, c.link); ok {
			id, err = r.createContainerWithRetry(ctx, threads.CreateContainerRequest{
				Text:     textWithURL,
				TopicTag: topicTag,
			})
			if err == nil {
				return id, textWithURL, LinkModeInText, nil
			}
			if isAuthError(err) || !isBadRequest(err) {
				return "", textWithURL, LinkModeInText, err
			}
			r.logger.Warn("threads rejected link_attachment and inline URL; publishing without link",
				"item_id", c.item.ID,
				"error", err,
			)
		} else {
			r.logger.Warn("threads rejected link_attachment and inline URL exceeds 500 chars; publishing without link",
				"item_id", c.item.ID,
				"error", err,
			)
		}
	}

	id, err := r.createContainerWithRetry(ctx, threads.CreateContainerRequest{
		Text:     c.text,
		TopicTag: topicTag,
	})
	if err != nil {
		return "", c.text, LinkModeNone, err
	}
	return id, c.text, LinkModeNone, nil
}

func (r *Runner) createContainerWithRetry(ctx context.Context, req threads.CreateContainerRequest) (string, error) {
	var lastErr error
	for attempt := 1; attempt <= r.maxAttempts; attempt++ {
		id, err := r.threads.CreateContainer(ctx, req)
		if err == nil {
			return id, nil
		}
		lastErr = err
		if isAuthError(err) || !isTransientError(err) || attempt == r.maxAttempts {
			return "", err
		}
		if sleepErr := r.sleep(ctx, r.retryDelay); sleepErr != nil {
			return "", sleepErr
		}
	}
	return "", lastErr
}

func (r *Runner) waitContainerFinished(ctx context.Context, containerID string) (bool, error) {
	if err := r.sleep(ctx, r.initialStatusDelay); err != nil {
		return false, err
	}

	var elapsed time.Duration
	for {
		st, err := r.threads.GetContainerStatus(ctx, containerID)
		if err != nil {
			if isAuthError(err) {
				return false, err
			}
			if elapsed >= r.statusPollTimeout {
				return false, fmt.Errorf("check container %s status: %w", containerID, err)
			}
		} else {
			switch st.Status {
			case "FINISHED":
				return false, nil
			case "PUBLISHED":
				return true, nil
			case "ERROR", "EXPIRED":
				return false, fmt.Errorf("container %s status %s: %s", containerID, st.Status, st.ErrorMessage)
			}
		}

		if elapsed >= r.statusPollTimeout {
			return false, fmt.Errorf("container %s did not reach FINISHED within %s", containerID, r.statusPollTimeout)
		}
		if err := r.sleep(ctx, r.statusPollInterval); err != nil {
			return false, err
		}
		elapsed += r.statusPollInterval
	}
}

func (r *Runner) publishContainerWithRetry(ctx context.Context, containerID string) (string, error) {
	var lastErr error
	for attempt := 1; attempt <= r.maxAttempts; attempt++ {
		postID, err := r.threads.PublishContainer(ctx, containerID)
		if err == nil {
			return postID, nil
		}
		lastErr = err
		if isAuthError(err) {
			return "", err
		}

		st, stErr := r.threads.GetContainerStatus(ctx, containerID)
		if stErr != nil {
			if isAuthError(stErr) {
				return "", stErr
			}
			return "", fmt.Errorf("publish failed (%w) and status check failed: %v", err, stErr)
		}
		switch st.Status {
		case "PUBLISHED":
			return st.ID, nil
		case "FINISHED":
			if attempt == r.maxAttempts {
				return "", lastErr
			}
			if sleepErr := r.sleep(ctx, r.retryDelay); sleepErr != nil {
				return "", sleepErr
			}
		default:
			return "", fmt.Errorf("publish failed (%w); container status is %s", err, st.Status)
		}
	}
	return "", lastErr
}

func (r *Runner) logSummary(out *Output) {
	r.logger.Info("finished Threads news run",
		"edition_id", out.EditionID,
		"items_read", out.ItemsRead,
		"expired", out.Expired,
		"already_posted", out.AlreadyPosted,
		"published", out.Published,
		"failed", out.Failed,
	)
}

func isAuthError(err error) bool {
	var apiErr *threads.APIError
	return errors.As(err, &apiErr) && apiErr.IsAuthError()
}

func isBadRequest(err error) bool {
	var apiErr *threads.APIError
	return errors.As(err, &apiErr) && apiErr.IsBadRequest()
}

func isTransientError(err error) bool {
	var apiErr *threads.APIError
	if errors.As(err, &apiErr) {
		return apiErr.IsRetryable()
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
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
