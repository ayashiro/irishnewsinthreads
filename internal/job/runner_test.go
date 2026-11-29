package job

import (
	"context"
	"errors"
	"testing"
	"time"

	"threads-news/internal/config"
	"threads-news/internal/gemini"
	"threads-news/internal/threads"
)

type stubFetcher struct {
	res *gemini.NewsResult
	err error
}

func (s *stubFetcher) FetchIrelandNewsHeadlines(ctx context.Context, language string, count int) (*gemini.NewsResult, error) {
	return s.res, s.err
}

type stubPublisher struct {
	postRes    *threads.PublishResult
	postErr    error
	replyFn    func(attempt int, replyToID, text string) (*threads.PublishResult, error)
	postCalls  int
	replyCalls int
}

func (s *stubPublisher) PublishTextPost(ctx context.Context, text, topicTag string) (*threads.PublishResult, error) {
	s.postCalls++
	return s.postRes, s.postErr
}

func (s *stubPublisher) PublishReplyPost(ctx context.Context, replyToID, text string) (*threads.PublishResult, error) {
	s.replyCalls++
	if s.replyFn != nil {
		return s.replyFn(s.replyCalls, replyToID, text)
	}
	return &threads.PublishResult{ContainerID: "rc", PostID: "rp"}, nil
}

func noOpSleep(context.Context, time.Duration) error { return nil }

func TestRunnerDryRunSkipsPublishing(t *testing.T) {
	fetcher := &stubFetcher{
		res: &gemini.NewsResult{
			PostText: "🇮🇪 アイルランドニュース",
			Sources:  []gemini.Source{{Title: "rte.ie", URI: "https://www.rte.ie/1"}},
		},
	}
	publisher := &stubPublisher{}

	runner := NewRunner(fetcher, publisher, WithSleepFunc(noOpSleep))
	cfg := config.Config{
		GeminiModel:     "gemini-test",
		PostLanguage:    "ja",
		NewsCount:       5,
		ThreadsTopicTag: "アイルランド生活",
		DryRun:          true,
	}

	out, err := runner.Run(context.Background(), cfg)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if !out.DryRun {
		t.Error("out.DryRun = false, want true")
	}
	if publisher.postCalls != 0 || publisher.replyCalls != 0 {
		t.Errorf("publisher called in dry run: post=%d reply=%d", publisher.postCalls, publisher.replyCalls)
	}
	if len(out.ReplyTexts) != 1 {
		t.Errorf("len(out.ReplyTexts) = %d, want 1", len(out.ReplyTexts))
	}
}

func TestRunnerPublishesPostAndRetriesReply(t *testing.T) {
	fetcher := &stubFetcher{
		res: &gemini.NewsResult{
			PostText: "🇮🇪 Ireland News",
			Sources:  []gemini.Source{{Title: "rte.ie", URI: "https://www.rte.ie/1"}},
		},
	}

	var replyParents []string
	publisher := &stubPublisher{
		postRes: &threads.PublishResult{ContainerID: "c-main", PostID: "p-main"},
		replyFn: func(attempt int, replyToID, text string) (*threads.PublishResult, error) {
			replyParents = append(replyParents, replyToID)
			if attempt < 2 {
				return nil, errors.New("parent not yet propagated")
			}
			return &threads.PublishResult{ContainerID: "c-reply", PostID: "p-reply"}, nil
		},
	}

	runner := NewRunner(fetcher, publisher, WithReplyRetry(3, 0), WithSleepFunc(noOpSleep))
	cfg := config.Config{
		PostLanguage:    "en",
		NewsCount:       5,
		ThreadsTopicTag: "Ireland",
		DryRun:          false,
	}

	out, err := runner.Run(context.Background(), cfg)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if out.Threads == nil || out.Threads.PostID != "p-main" {
		t.Fatalf("unexpected main post result: %+v", out.Threads)
	}
	if len(out.Replies) != 1 || out.Replies[0].PostID != "p-reply" {
		t.Fatalf("unexpected replies: %+v", out.Replies)
	}
	if publisher.replyCalls != 2 {
		t.Errorf("replyCalls = %d, want 2", publisher.replyCalls)
	}
	if len(replyParents) != 2 || replyParents[0] != "p-main" || replyParents[1] != "p-main" {
		t.Errorf("replyParents = %v, want [p-main p-main]", replyParents)
	}
}

func TestRunnerReplyExhaustedDoesNotFailJobAfterMainPost(t *testing.T) {
	fetcher := &stubFetcher{
		res: &gemini.NewsResult{
			PostText: "🇮🇪 Ireland News",
			Sources:  []gemini.Source{{Title: "rte.ie", URI: "https://www.rte.ie/1"}},
		},
	}
	publisher := &stubPublisher{
		postRes: &threads.PublishResult{ContainerID: "c-main", PostID: "p-main"},
		replyFn: func(attempt int, replyToID, text string) (*threads.PublishResult, error) {
			return nil, errors.New("persistent reply error")
		},
	}

	runner := NewRunner(fetcher, publisher, WithReplyRetry(3, 0), WithSleepFunc(noOpSleep))
	out, err := runner.Run(context.Background(), config.Config{PostLanguage: "en"})
	if err != nil {
		t.Fatalf("Run() error = %v, want nil when main post succeeded", err)
	}
	if out.Threads == nil || out.Threads.PostID != "p-main" {
		t.Fatalf("unexpected main post: %+v", out.Threads)
	}
	if len(out.Replies) != 0 {
		t.Errorf("len(out.Replies) = %d, want 0", len(out.Replies))
	}
	if publisher.replyCalls != 3 {
		t.Errorf("replyCalls = %d, want 3", publisher.replyCalls)
	}
}

func TestRunnerContextCancellationDuringReplyReturnsError(t *testing.T) {
	fetcher := &stubFetcher{
		res: &gemini.NewsResult{
			PostText: "🇮🇪 Ireland News",
			Sources:  []gemini.Source{{Title: "rte.ie", URI: "https://www.rte.ie/1"}},
		},
	}
	publisher := &stubPublisher{
		postRes: &threads.PublishResult{ContainerID: "c-main", PostID: "p-main"},
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	runner := NewRunner(fetcher, publisher, WithReplyRetry(3, time.Second))
	_, err := runner.Run(ctx, config.Config{PostLanguage: "en"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Run() error = %v, want context.Canceled", err)
	}
}
