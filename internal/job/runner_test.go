package job

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"
	_ "time/tzdata"

	"threads-news/internal/config"
	"threads-news/internal/firestore"
	"threads-news/internal/threads"
)

type fakeEditionReader struct {
	ed       *firestore.Edition
	err      error
	gotEdIDs []string
}

func (f *fakeEditionReader) GetEdition(_ context.Context, editionID string) (*firestore.Edition, error) {
	f.gotEdIDs = append(f.gotEdIDs, editionID)
	if f.err != nil {
		return nil, f.err
	}
	return f.ed, nil
}

type fakeThreadsClient struct {
	recentPosts   []threads.Post
	recentErr     error
	createCalls   []threads.CreateContainerRequest
	createFn      func(req threads.CreateContainerRequest) (string, error)
	statusFn      func(containerID string) (*threads.ContainerStatus, error)
	publishFn     func(containerID string) (string, error)
	publishCalls  []string
	nextContainer int
}

func (f *fakeThreadsClient) GetRecentPosts(_ context.Context, _ int) ([]threads.Post, error) {
	if f.recentErr != nil {
		return nil, f.recentErr
	}
	return f.recentPosts, nil
}

func (f *fakeThreadsClient) CreateContainer(_ context.Context, req threads.CreateContainerRequest) (string, error) {
	f.createCalls = append(f.createCalls, req)
	if f.createFn != nil {
		return f.createFn(req)
	}
	f.nextContainer++
	return fmt.Sprintf("c-%d", f.nextContainer), nil
}

func (f *fakeThreadsClient) GetContainerStatus(_ context.Context, containerID string) (*threads.ContainerStatus, error) {
	if f.statusFn != nil {
		return f.statusFn(containerID)
	}
	return &threads.ContainerStatus{ID: containerID, Status: "FINISHED"}, nil
}

func (f *fakeThreadsClient) PublishContainer(_ context.Context, containerID string) (string, error) {
	f.publishCalls = append(f.publishCalls, containerID)
	if f.publishFn != nil {
		return f.publishFn(containerID)
	}
	return "post-" + containerID, nil
}

func baseConfig() config.Config {
	return config.Config{
		GCPProjectID:        "renbaitter",
		FirestoreDatabaseID: "ireland-news",
		Timezone:            "Europe/Dublin",
		NewsCount:           5,
		ThreadsUserID:       "u1",
		ThreadsAccessToken:  "tok",
		ThreadsTopicTag:     "アイルランド生活",
	}
}

func noSleep(_ context.Context, _ time.Duration) error { return nil }

func TestRunThreeItemsIndependentPostsAndURLRules(t *testing.T) {
	dublin, _ := time.LoadLocation("Europe/Dublin")
	now := time.Date(2026, 12, 24, 8, 0, 0, 0, dublin)

	ed := &firestore.Edition{
		EditionID: "2026-12-24-am",
		Status:    "ready",
		Items: []firestore.Item{
			{ID: "1", Headline: "見出し1", Lead: "リード1", Detail: "詳細1", URL: "https://rte.ie/1", URLVerified: true},
			{ID: "2", Headline: "見出し2", Lead: "リード2", URL: "https://example.com/unverified", URLVerified: false},
			{ID: "3", Headline: "見出し3", Lead: "リード3", URL: "", URLVerified: true},
		},
	}

	tc := &fakeThreadsClient{}
	r := NewRunner(&fakeEditionReader{ed: ed}, tc, WithNowFunc(func() time.Time { return now }), WithSleepFunc(noSleep))

	out, err := r.Run(context.Background(), baseConfig())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out.Published != 3 || out.Failed != 0 || len(tc.createCalls) != 3 || len(tc.publishCalls) != 3 {
		t.Fatalf("unexpected output: %+v, creates=%d, publishes=%d", out, len(tc.createCalls), len(tc.publishCalls))
	}
	if tc.createCalls[0].LinkAttachment != "https://rte.ie/1" || out.Posts[0].LinkMode != LinkModeAttached {
		t.Errorf("item 1 should use link_attachment: call=%+v, post=%+v", tc.createCalls[0], out.Posts[0])
	}
	if tc.createCalls[1].LinkAttachment != "" || strings.Contains(tc.createCalls[1].Text, "unverified") {
		t.Errorf("item 2 unverified URL must not be sent: %+v", tc.createCalls[1])
	}
	if tc.createCalls[2].LinkAttachment != "" || out.Posts[2].LinkMode != LinkModeNone {
		t.Errorf("item 3 empty URL must not be sent: %+v", tc.createCalls[2])
	}
}

func TestRunLinkFallbackToInTextThenNoLink(t *testing.T) {
	dublin, _ := time.LoadLocation("Europe/Dublin")
	now := time.Date(2026, 12, 24, 8, 0, 0, 0, dublin)

	ed := &firestore.Edition{
		EditionID: "2026-12-24-am",
		Status:    "ready",
		Items: []firestore.Item{
			{ID: "1", Headline: "見出し1", Lead: "リード1", URL: "https://rte.ie/fallback-text", URLVerified: true},
			{ID: "2", Headline: "見出し2", Lead: "リード2", URL: "https://rte.ie/fallback-none", URLVerified: true},
		},
	}

	tc := &fakeThreadsClient{
		createFn: func(req threads.CreateContainerRequest) (string, error) {
			if req.LinkAttachment != "" {
				return "", &threads.APIError{StatusCode: http.StatusBadRequest, Code: 100, Message: "bad link"}
			}
			if strings.Contains(req.Text, "fallback-none") {
				return "", &threads.APIError{StatusCode: http.StatusBadRequest, Code: 100, Message: "bad inline link"}
			}
			return "c-ok", nil
		},
	}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	r := NewRunner(&fakeEditionReader{ed: ed}, tc, WithLogger(logger), WithNowFunc(func() time.Time { return now }), WithSleepFunc(noSleep))

	out, err := r.Run(context.Background(), baseConfig())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out.Published != 2 {
		t.Fatalf("Published = %d, want 2", out.Published)
	}
	if out.Posts[0].LinkMode != LinkModeInText || !strings.HasSuffix(out.Posts[0].Text, "\nhttps://rte.ie/fallback-text") {
		t.Errorf("item 1 expected in_text fallback, got %+v", out.Posts[0])
	}
	if out.Posts[1].LinkMode != LinkModeNone || strings.Contains(out.Posts[1].Text, "fallback-none") {
		t.Errorf("item 2 expected no-link fallback, got %+v", out.Posts[1])
	}
	if !strings.Contains(logBuf.String(), "publishing without link") {
		t.Errorf("expected warning log for no-link fallback, got %s", logBuf.String())
	}
}

func TestRunExpiredAndNoValidUntil(t *testing.T) {
	dublin, _ := time.LoadLocation("Europe/Dublin")
	now := time.Date(2026, 12, 24, 14, 0, 0, 0, dublin)

	ed := &firestore.Edition{
		EditionID: "2026-12-24-noon",
		Status:    "ready",
		Items: []firestore.Item{
			{ID: "expired-past", Headline: "期限切れ", Lead: "リード", ValidUntil: now.Add(-time.Minute)},
			{ID: "expired-equal", Headline: "ちょうど期限", Lead: "リード", ValidUntil: now},
			{ID: "valid-future", Headline: "有効", Lead: "リード", ValidUntil: now.Add(time.Hour)},
			{ID: "no-expiry", Headline: "無期限", Lead: "リード"},
		},
	}

	tc := &fakeThreadsClient{}
	r := NewRunner(&fakeEditionReader{ed: ed}, tc, WithNowFunc(func() time.Time { return now }), WithSleepFunc(noSleep))

	out, err := r.Run(context.Background(), baseConfig())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out.Expired != 2 || out.Published != 2 {
		t.Fatalf("got Expired=%d Published=%d, want 2 and 2", out.Expired, out.Published)
	}
}

func TestRunDeduplicationPartialRetryAndLaterEditionSameHeadline(t *testing.T) {
	dublin, _ := time.LoadLocation("Europe/Dublin")

	t.Run("second run publishes nothing and partial retry publishes remaining without pulling 6th item", func(t *testing.T) {
		now := time.Date(2026, 12, 24, 8, 5, 0, 0, dublin)
		items := []firestore.Item{
			{ID: "1", Headline: "見出し1", Lead: "L1"},
			{ID: "2", Headline: "見出し2", Lead: "L2"},
			{ID: "3", Headline: "見出し3", Lead: "L3"},
			{ID: "4", Headline: "見出し4", Lead: "L4"},
			{ID: "5", Headline: "見出し5", Lead: "L5"},
			{ID: "6", Headline: "見出し6", Lead: "L6"},
		}
		ed := &firestore.Edition{EditionID: "2026-12-24-am", Status: "ready", Items: items}

		// Simulate retry after first 2 items were already posted in the AM slot.
		tc := &fakeThreadsClient{
			recentPosts: []threads.Post{
				{ID: "p1", Text: "【見出し1】\nL1", Timestamp: time.Date(2026, 12, 24, 8, 0, 10, 0, dublin)},
				{ID: "p2", Text: "【見出し2】\nL2", Timestamp: time.Date(2026, 12, 24, 8, 0, 20, 0, dublin)},
			},
		}
		r := NewRunner(&fakeEditionReader{ed: ed}, tc, WithNowFunc(func() time.Time { return now }), WithSleepFunc(noSleep))

		out, err := r.Run(context.Background(), baseConfig())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if out.AlreadyPosted != 2 || out.Published != 3 {
			t.Fatalf("got AlreadyPosted=%d Published=%d, want 2 and 3", out.AlreadyPosted, out.Published)
		}
		for _, p := range out.Posts {
			if p.ItemID == "6" {
				t.Fatal("retry must not pull in the 6th item")
			}
		}

		// Full second run: all 5 already posted -> publishes nothing.
		tcAll := &fakeThreadsClient{
			recentPosts: []threads.Post{
				{ID: "p1", Text: "【見出し1】\nL1", Timestamp: time.Date(2026, 12, 24, 8, 0, 10, 0, dublin)},
				{ID: "p2", Text: "【見出し2】\nL2", Timestamp: time.Date(2026, 12, 24, 8, 0, 20, 0, dublin)},
				{ID: "p3", Text: "【見出し3】\nL3", Timestamp: time.Date(2026, 12, 24, 8, 0, 30, 0, dublin)},
				{ID: "p4", Text: "【見出し4】\nL4", Timestamp: time.Date(2026, 12, 24, 8, 0, 40, 0, dublin)},
				{ID: "p5", Text: "【見出し5】\nL5", Timestamp: time.Date(2026, 12, 24, 8, 0, 50, 0, dublin)},
			},
		}
		r2 := NewRunner(&fakeEditionReader{ed: ed}, tcAll, WithNowFunc(func() time.Time { return now }), WithSleepFunc(noSleep))
		out2, err := r2.Run(context.Background(), baseConfig())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if out2.Published != 0 || out2.AlreadyPosted != 5 || len(tcAll.publishCalls) != 0 {
			t.Fatalf("second run should publish nothing: %+v", out2)
		}
	})

	t.Run("same headline in later edition on same day is published", func(t *testing.T) {
		now := time.Date(2026, 12, 24, 14, 0, 0, 0, dublin)
		ed := &firestore.Edition{
			EditionID: "2026-12-24-noon",
			Status:    "ready",
			Items:     []firestore.Item{{ID: "1", Headline: "強風警報", Lead: "午後に更新"}},
		}
		tc := &fakeThreadsClient{
			recentPosts: []threads.Post{
				// Posted during AM slot (before 12:00 Dublin)
				{ID: "p-am", Text: "【強風警報】\n午前の警報", Timestamp: time.Date(2026, 12, 24, 8, 0, 12, 0, dublin)},
			},
		}
		r := NewRunner(&fakeEditionReader{ed: ed}, tc, WithNowFunc(func() time.Time { return now }), WithSleepFunc(noSleep))

		out, err := r.Run(context.Background(), baseConfig())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if out.Published != 1 || out.AlreadyPosted != 0 {
			t.Fatalf("expected same headline in noon slot to publish, got %+v", out)
		}
	})
}

func TestRunPublishTimeoutWithPublishedStatusDoesNotRepublish(t *testing.T) {
	dublin, _ := time.LoadLocation("Europe/Dublin")
	now := time.Date(2026, 12, 24, 8, 0, 0, 0, dublin)
	ed := &firestore.Edition{
		EditionID: "2026-12-24-am",
		Status:    "ready",
		Items:     []firestore.Item{{ID: "1", Headline: "見出し", Lead: "リード"}},
	}

	statusCalls := 0
	tc := &fakeThreadsClient{
		statusFn: func(containerID string) (*threads.ContainerStatus, error) {
			statusCalls++
			if statusCalls == 1 {
				return &threads.ContainerStatus{ID: containerID, Status: "FINISHED"}, nil
			}
			// After publish timed out, status reports PUBLISHED.
			return &threads.ContainerStatus{ID: containerID, Status: "PUBLISHED"}, nil
		},
		publishFn: func(containerID string) (string, error) {
			return "", context.DeadlineExceeded
		},
	}

	r := NewRunner(&fakeEditionReader{ed: ed}, tc, WithNowFunc(func() time.Time { return now }), WithSleepFunc(noSleep))
	out, err := r.Run(context.Background(), baseConfig())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out.Published != 1 || out.Failed != 0 || len(tc.publishCalls) != 1 {
		t.Fatalf("expected single publish call counted as published, got out=%+v calls=%d", out, len(tc.publishCalls))
	}
}

func TestRunRecentPostsFailurePublishesNothing(t *testing.T) {
	dublin, _ := time.LoadLocation("Europe/Dublin")
	now := time.Date(2026, 12, 24, 8, 0, 0, 0, dublin)
	ed := &firestore.Edition{
		EditionID: "2026-12-24-am",
		Status:    "ready",
		Items:     []firestore.Item{{ID: "1", Headline: "見出し", Lead: "リード"}},
	}
	tc := &fakeThreadsClient{recentErr: errors.New("network down")}
	r := NewRunner(&fakeEditionReader{ed: ed}, tc, WithNowFunc(func() time.Time { return now }), WithSleepFunc(noSleep))

	if _, err := r.Run(context.Background(), baseConfig()); err == nil {
		t.Fatal("expected error when recent posts cannot be read")
	}
	if len(tc.createCalls) != 0 || len(tc.publishCalls) != 0 {
		t.Fatal("must not publish anything when recent posts fail")
	}
}

func TestRunMissingAndEmptyEdition(t *testing.T) {
	dublin, _ := time.LoadLocation("Europe/Dublin")
	now := time.Date(2026, 12, 24, 8, 0, 0, 0, dublin)

	t.Run("missing edition returns error", func(t *testing.T) {
		tc := &fakeThreadsClient{}
		r := NewRunner(&fakeEditionReader{err: firestore.ErrNotFound}, tc, WithNowFunc(func() time.Time { return now }), WithSleepFunc(noSleep))
		_, err := r.Run(context.Background(), baseConfig())
		if !errors.Is(err, firestore.ErrNotFound) {
			t.Fatalf("want ErrNotFound, got %v", err)
		}
		if len(tc.publishCalls) != 0 {
			t.Fatal("must not publish")
		}
	})

	t.Run("empty edition succeeds", func(t *testing.T) {
		tc := &fakeThreadsClient{}
		ed := &firestore.Edition{EditionID: "2026-12-24-am", Status: "empty"}
		r := NewRunner(&fakeEditionReader{ed: ed}, tc, WithNowFunc(func() time.Time { return now }), WithSleepFunc(noSleep))
		out, err := r.Run(context.Background(), baseConfig())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if out.Published != 0 || len(tc.publishCalls) != 0 {
			t.Fatalf("expected 0 published, got %+v", out)
		}
	})
}

func TestRunOneFailedItemContinuesAndExitsWithError(t *testing.T) {
	dublin, _ := time.LoadLocation("Europe/Dublin")
	now := time.Date(2026, 12, 24, 8, 0, 0, 0, dublin)
	ed := &firestore.Edition{
		EditionID: "2026-12-24-am",
		Status:    "ready",
		Items: []firestore.Item{
			{ID: "1", Headline: "失敗アイテム", Lead: "L1"},
			{ID: "2", Headline: "成功アイテム", Lead: "L2"},
		},
	}

	tc := &fakeThreadsClient{
		statusFn: func(containerID string) (*threads.ContainerStatus, error) {
			if containerID == "c-1" {
				return &threads.ContainerStatus{ID: containerID, Status: "ERROR", ErrorMessage: "bad media"}, nil
			}
			return &threads.ContainerStatus{ID: containerID, Status: "FINISHED"}, nil
		},
	}

	r := NewRunner(&fakeEditionReader{ed: ed}, tc, WithNowFunc(func() time.Time { return now }), WithSleepFunc(noSleep))
	out, err := r.Run(context.Background(), baseConfig())
	if err == nil {
		t.Fatal("expected error when one item fails")
	}
	if out.Failed != 1 || out.Published != 1 {
		t.Fatalf("got Failed=%d Published=%d, want 1 and 1", out.Failed, out.Published)
	}
}

func TestRunAuthErrorStopsImmediately(t *testing.T) {
	dublin, _ := time.LoadLocation("Europe/Dublin")
	now := time.Date(2026, 12, 24, 8, 0, 0, 0, dublin)
	ed := &firestore.Edition{
		EditionID: "2026-12-24-am",
		Status:    "ready",
		Items: []firestore.Item{
			{ID: "1", Headline: "H1", Lead: "L1"},
			{ID: "2", Headline: "H2", Lead: "L2"},
		},
	}
	tc := &fakeThreadsClient{
		createFn: func(req threads.CreateContainerRequest) (string, error) {
			return "", &threads.APIError{StatusCode: http.StatusBadRequest, Code: 190, Message: "invalid token"}
		},
	}
	r := NewRunner(&fakeEditionReader{ed: ed}, tc, WithNowFunc(func() time.Time { return now }), WithSleepFunc(noSleep))
	out, err := r.Run(context.Background(), baseConfig())
	if err == nil {
		t.Fatal("expected auth error")
	}
	if len(tc.createCalls) != 1 || out.Failed != 1 || out.Published != 0 {
		t.Fatalf("expected immediate stop after 1st item, calls=%d out=%+v", len(tc.createCalls), out)
	}
}

func TestRunDryRunDoesNotCallThreads(t *testing.T) {
	dublin, _ := time.LoadLocation("Europe/Dublin")
	now := time.Date(2026, 12, 24, 8, 0, 0, 0, dublin)
	ed := &firestore.Edition{
		EditionID: "2026-12-24-am",
		Status:    "ready",
		Items: []firestore.Item{
			{ID: "1", Headline: "見出し", Lead: "リード", URL: "https://rte.ie/1", URLVerified: true},
		},
	}
	cfg := baseConfig()
	cfg.DryRun = true
	cfg.ThreadsUserID = ""
	cfg.ThreadsAccessToken = ""

	// Pass nil ThreadsClient to prove dry run needs no Threads client or credentials.
	r := NewRunner(&fakeEditionReader{ed: ed}, nil, WithNowFunc(func() time.Time { return now }), WithSleepFunc(noSleep))
	out, err := r.Run(context.Background(), cfg)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(out.Posts) != 1 || out.Posts[0].Link != "https://rte.ie/1" || out.Posts[0].CharCount == 0 {
		t.Fatalf("unexpected dry run output: %+v", out)
	}
}

func TestRunRetriesTransientCreateAndPublishFinished(t *testing.T) {
	dublin, _ := time.LoadLocation("Europe/Dublin")
	now := time.Date(2026, 12, 24, 8, 0, 0, 0, dublin)
	ed := &firestore.Edition{
		EditionID: "2026-12-24-am",
		Status:    "ready",
		Items:     []firestore.Item{{ID: "1", Headline: "見出し", Lead: "リード"}},
	}

	createTries := 0
	pubTries := 0
	tc := &fakeThreadsClient{
		createFn: func(req threads.CreateContainerRequest) (string, error) {
			createTries++
			if createTries == 1 {
				return "", &threads.APIError{StatusCode: http.StatusTooManyRequests, Message: "rate limited"}
			}
			return "c-retry", nil
		},
		publishFn: func(containerID string) (string, error) {
			pubTries++
			if pubTries == 1 {
				return "", &threads.APIError{StatusCode: http.StatusInternalServerError, Message: "server err"}
			}
			return "post-ok", nil
		},
	}

	r := NewRunner(&fakeEditionReader{ed: ed}, tc, WithNowFunc(func() time.Time { return now }), WithSleepFunc(noSleep))
	out, err := r.Run(context.Background(), baseConfig())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if createTries != 2 || pubTries != 2 || out.Published != 1 {
		t.Fatalf("createTries=%d pubTries=%d out=%+v", createTries, pubTries, out)
	}
}

func TestRunContainerPollTimeout(t *testing.T) {
	dublin, _ := time.LoadLocation("Europe/Dublin")
	now := time.Date(2026, 12, 24, 8, 0, 0, 0, dublin)
	ed := &firestore.Edition{
		EditionID: "2026-12-24-am",
		Status:    "ready",
		Items:     []firestore.Item{{ID: "1", Headline: "見出し", Lead: "リード"}},
	}
	tc := &fakeThreadsClient{
		statusFn: func(containerID string) (*threads.ContainerStatus, error) {
			return &threads.ContainerStatus{ID: containerID, Status: "IN_PROGRESS"}, nil
		},
	}
	r := NewRunner(&fakeEditionReader{ed: ed}, tc, WithNowFunc(func() time.Time { return now }), WithSleepFunc(noSleep))
	out, err := r.Run(context.Background(), baseConfig())
	if err == nil || out.Failed != 1 {
		t.Fatalf("expected poll timeout failure, err=%v out=%+v", err, out)
	}
}

func TestRunEdgeCasesAndErrorPaths(t *testing.T) {
	dublin, _ := time.LoadLocation("Europe/Dublin")
	now := time.Date(2026, 12, 24, 8, 0, 0, 0, dublin)

	t.Run("nil edition reader, invalid timezone, nil threads client, invalid editionID", func(t *testing.T) {
		if _, err := NewRunner(nil, nil).Run(context.Background(), baseConfig()); err == nil {
			t.Error("expected error for nil edition reader")
		}
		badTZ := baseConfig()
		badTZ.Timezone = "Invalid/Zone"
		if _, err := NewRunner(&fakeEditionReader{}, nil).Run(context.Background(), badTZ); err == nil {
			t.Error("expected error for invalid timezone")
		}
		ed := &firestore.Edition{
			EditionID: "bad-edition",
			Status:    "ready",
			Items:     []firestore.Item{{ID: "1", Headline: "H", Lead: "L"}},
		}
		if _, err := NewRunner(&fakeEditionReader{ed: ed}, nil, WithNowFunc(func() time.Time { return now })).Run(context.Background(), baseConfig()); err == nil {
			t.Error("expected error for nil threads client")
		}
		badEdCfg := baseConfig()
		badEdCfg.EditionID = "invalid-edition"
		if _, err := NewRunner(&fakeEditionReader{ed: ed}, &fakeThreadsClient{}, WithNowFunc(func() time.Time { return now })).Run(context.Background(), badEdCfg); err == nil {
			t.Error("expected error for invalid edition ID slot start")
		}
	})

	t.Run("all items skipped or expired exits cleanly", func(t *testing.T) {
		ed := &firestore.Edition{
			EditionID: "2026-12-24-am",
			Status:    "ready",
			Items: []firestore.Item{
				{ID: "1", Headline: "", Lead: "L"},
				{ID: "2", Headline: "H", Lead: "L", ValidUntil: now.Add(-time.Second)},
			},
		}
		r := NewRunner(&fakeEditionReader{ed: ed}, &fakeThreadsClient{}, WithNowFunc(func() time.Time { return now }), WithSleepFunc(noSleep))
		out, err := r.Run(context.Background(), baseConfig())
		if err != nil || out.Expired != 1 || out.Published != 0 {
			t.Fatalf("unexpected result: err=%v out=%+v", err, out)
		}
	})

	t.Run("link rejected and inline URL exceeds 500 chars falls back to no link", func(t *testing.T) {
		ed := &firestore.Edition{
			EditionID: "2026-12-24-am",
			Status:    "ready",
			Items: []firestore.Item{
				{ID: "1", Headline: "見出し", Lead: strings.Repeat("あ", 485), URL: "https://rte.ie/very-long-article-path", URLVerified: true},
			},
		}
		tc := &fakeThreadsClient{
			createFn: func(req threads.CreateContainerRequest) (string, error) {
				if req.LinkAttachment != "" {
					return "", &threads.APIError{StatusCode: http.StatusBadRequest, Code: 100, Message: "rejected"}
				}
				return "c-nolink", nil
			},
		}
		r := NewRunner(&fakeEditionReader{ed: ed}, tc, WithNowFunc(func() time.Time { return now }), WithSleepFunc(noSleep))
		out, err := r.Run(context.Background(), baseConfig())
		if err != nil || out.Published != 1 || out.Posts[0].LinkMode != LinkModeNone {
			t.Fatalf("expected no-link fallback, err=%v out=%+v", err, out)
		}
	})

	t.Run("publish failure with status check failure or non-FINISHED status does not retry", func(t *testing.T) {
		ed := &firestore.Edition{
			EditionID: "2026-12-24-am",
			Status:    "ready",
			Items:     []firestore.Item{{ID: "1", Headline: "H", Lead: "L"}},
		}
		statusCalls := 0
		tc := &fakeThreadsClient{
			statusFn: func(containerID string) (*threads.ContainerStatus, error) {
				statusCalls++
				if statusCalls == 1 {
					return &threads.ContainerStatus{ID: containerID, Status: "FINISHED"}, nil
				}
				return nil, errors.New("status unreachable")
			},
			publishFn: func(containerID string) (string, error) {
				return "", errors.New("timeout")
			},
		}
		r := NewRunner(&fakeEditionReader{ed: ed}, tc, WithNowFunc(func() time.Time { return now }), WithSleepFunc(noSleep))
		if _, err := r.Run(context.Background(), baseConfig()); err == nil || len(tc.publishCalls) != 1 {
			t.Fatalf("expected single publish attempt and error, err=%v calls=%d", err, len(tc.publishCalls))
		}

		// Non-FINISHED status (e.g. ERROR) after publish failure does not retry.
		statusCalls = 0
		tc2 := &fakeThreadsClient{
			statusFn: func(containerID string) (*threads.ContainerStatus, error) {
				statusCalls++
				if statusCalls == 1 {
					return &threads.ContainerStatus{ID: containerID, Status: "FINISHED"}, nil
				}
				return &threads.ContainerStatus{ID: containerID, Status: "ERROR"}, nil
			},
			publishFn: func(containerID string) (string, error) {
				return "", errors.New("publish error")
			},
		}
		r2 := NewRunner(&fakeEditionReader{ed: ed}, tc2, WithNowFunc(func() time.Time { return now }), WithSleepFunc(noSleep))
		if _, err := r2.Run(context.Background(), baseConfig()); err == nil || len(tc2.publishCalls) != 1 {
			t.Fatalf("expected no retry on ERROR status, err=%v calls=%d", err, len(tc2.publishCalls))
		}
	})

	t.Run("container already PUBLISHED during wait skips PublishContainer", func(t *testing.T) {
		ed := &firestore.Edition{
			EditionID: "2026-12-24-am",
			Status:    "ready",
			Items:     []firestore.Item{{ID: "1", Headline: "H", Lead: "L"}},
		}
		tc := &fakeThreadsClient{
			statusFn: func(containerID string) (*threads.ContainerStatus, error) {
				return &threads.ContainerStatus{ID: containerID, Status: "PUBLISHED"}, nil
			},
		}
		r := NewRunner(&fakeEditionReader{ed: ed}, tc, WithNowFunc(func() time.Time { return now }), WithSleepFunc(noSleep))
		out, err := r.Run(context.Background(), baseConfig())
		if err != nil || out.Published != 1 || len(tc.publishCalls) != 0 {
			t.Fatalf("expected PUBLISHED status to skip publish call, err=%v out=%+v calls=%d", err, out, len(tc.publishCalls))
		}
	})

	t.Run("sleepWithContext", func(t *testing.T) {
		if err := sleepWithContext(context.Background(), 0); err != nil {
			t.Errorf("sleep(0) = %v", err)
		}
		if err := sleepWithContext(context.Background(), time.Millisecond); err != nil {
			t.Errorf("sleep(1ms) = %v", err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if !errors.Is(sleepWithContext(ctx, time.Second), context.Canceled) {
			t.Error("expected context.Canceled")
		}
	})
}
