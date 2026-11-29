package job

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"

	"threads-news/internal/config"
	"threads-news/internal/gemini"
	"threads-news/internal/threads"
)

const (
	defaultReplyAttempts = 3
	defaultReplyDelay    = 6 * time.Second
)

// NewsFetcher retrieves formatted Ireland news headlines and their sources.
type NewsFetcher interface {
	FetchIrelandNewsHeadlines(ctx context.Context, language string, count int) (*gemini.NewsResult, error)
}

// Publisher posts text updates and replies to Threads.
type Publisher interface {
	PublishTextPost(ctx context.Context, text, topicTag string) (*threads.PublishResult, error)
	PublishReplyPost(ctx context.Context, replyToID, text string) (*threads.PublishResult, error)
}

// Output represents the structured summary produced by a job execution.
type Output struct {
	DryRun     bool                    `json:"dry_run"`
	TopicTag   string                  `json:"topic_tag,omitempty"`
	PostText   string                  `json:"post_text"`
	ReplyTexts []string                `json:"reply_texts,omitempty"`
	Sources    []gemini.Source         `json:"sources,omitempty"`
	Threads    *threads.PublishResult  `json:"threads,omitempty"`
	Replies    []threads.PublishResult `json:"replies,omitempty"`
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

// WithReplyRetry overrides the reply retry count and delay between attempts.
func WithReplyRetry(attempts int, delay time.Duration) Option {
	return func(r *Runner) {
		if attempts > 0 {
			r.replyAttempts = attempts
		}
		if delay >= 0 {
			r.replyDelay = delay
		}
	}
}

// WithSleepFunc overrides the sleep implementation used between reply attempts.
func WithSleepFunc(fn func(context.Context, time.Duration) error) Option {
	return func(r *Runner) {
		if fn != nil {
			r.sleep = fn
		}
	}
}

// Runner orchestrates fetching news from Gemini and publishing it to Threads.
type Runner struct {
	fetcher       NewsFetcher
	publisher     Publisher
	logger        *slog.Logger
	replyAttempts int
	replyDelay    time.Duration
	sleep         func(context.Context, time.Duration) error
}

// NewRunner constructs a new Runner with default retry and logging settings.
func NewRunner(fetcher NewsFetcher, publisher Publisher, opts ...Option) *Runner {
	r := &Runner{
		fetcher:       fetcher,
		publisher:     publisher,
		logger:        slog.New(slog.NewTextHandler(io.Discard, nil)),
		replyAttempts: defaultReplyAttempts,
		replyDelay:    defaultReplyDelay,
		sleep:         sleepWithContext,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(r)
		}
	}
	return r
}

// Run executes the end-to-end news fetch and Threads publish workflow.
func (r *Runner) Run(ctx context.Context, cfg config.Config) (*Output, error) {
	if r.fetcher == nil {
		return nil, errors.New("news fetcher is not configured")
	}

	r.logger.Info("starting Ireland news Threads job",
		"model", cfg.GeminiModel,
		"language", cfg.PostLanguage,
		"dry_run", cfg.DryRun,
	)

	news, err := r.fetcher.FetchIrelandNewsHeadlines(ctx, cfg.PostLanguage, cfg.NewsCount)
	if err != nil {
		return nil, fmt.Errorf("fetch news from gemini: %w", err)
	}

	replyTexts := threads.BuildSourceReplies(toSourceLinks(news.Sources), cfg.PostLanguage)

	out := &Output{
		DryRun:     cfg.DryRun,
		TopicTag:   cfg.ThreadsTopicTag,
		PostText:   news.PostText,
		ReplyTexts: replyTexts,
		Sources:    news.Sources,
	}

	if cfg.DryRun {
		r.logger.Info("dry run completed; skipped publishing to Threads")
		return out, nil
	}

	if r.publisher == nil {
		return nil, errors.New("threads publisher is not configured")
	}

	pubRes, err := r.publisher.PublishTextPost(ctx, news.PostText, cfg.ThreadsTopicTag)
	if err != nil {
		return nil, fmt.Errorf("publish to threads: %w", err)
	}
	out.Threads = pubRes
	r.logger.Info("published Ireland news to Threads",
		"post_id", pubRes.PostID,
		"container_id", pubRes.ContainerID,
	)

	parentID := pubRes.PostID
	for i, replyText := range replyTexts {
		repRes, err := r.publishReplyWithRetry(ctx, i, parentID, replyText)
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return out, fmt.Errorf("context cancelled while publishing reply %d: %w", i, err)
			}
			// Main post is already published; log and stop posting further replies
			// without failing the job to avoid duplicate main posts on Cloud Run retries.
			r.logger.Error("failed to publish reply to threads",
				"reply_index", i,
				"parent_id", parentID,
				"error", err,
			)
			break
		}
		r.logger.Info("published source links reply to Threads",
			"reply_index", i,
			"post_id", repRes.PostID,
			"parent_id", parentID,
		)
		out.Replies = append(out.Replies, *repRes)
		parentID = repRes.PostID
	}

	return out, nil
}

func (r *Runner) publishReplyWithRetry(ctx context.Context, index int, parentID, replyText string) (*threads.PublishResult, error) {
	var lastErr error
	for attempt := 1; attempt <= r.replyAttempts; attempt++ {
		if err := r.sleep(ctx, r.replyDelay); err != nil {
			return nil, err
		}

		res, err := r.publisher.PublishReplyPost(ctx, parentID, replyText)
		if err == nil {
			return res, nil
		}
		lastErr = err
		r.logger.Warn("reply attempt failed; retrying",
			"reply_index", index,
			"attempt", attempt,
			"parent_id", parentID,
			"error", err,
		)
	}
	return nil, lastErr
}

func toSourceLinks(sources []gemini.Source) []threads.SourceLink {
	if len(sources) == 0 {
		return nil
	}
	links := make([]threads.SourceLink, 0, len(sources))
	for _, s := range sources {
		links = append(links, threads.SourceLink{
			Title: s.Title,
			URI:   s.URI,
		})
	}
	return links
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
