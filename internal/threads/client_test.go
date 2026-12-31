package threads

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestCreateContainer(t *testing.T) {
	var gotForm map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1.0/user-1/threads" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		gotForm = map[string]string{}
		for k := range r.PostForm {
			gotForm[k] = r.PostForm.Get(k)
		}
		_, _ = io.WriteString(w, `{"id":"container-123"}`)
	}))
	defer srv.Close()

	c := NewClient("user-1", "secret-tok", WithBaseURL(srv.URL), WithHTTPClient(srv.Client()))
	id, err := c.CreateContainer(context.Background(), CreateContainerRequest{
		Text:           "【速報】テスト",
		TopicTag:       "#アイルランド.生活&",
		LinkAttachment: "https://rte.ie/news/1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if id != "container-123" {
		t.Errorf("id = %q, want container-123", id)
	}
	if gotForm["media_type"] != "TEXT" {
		t.Errorf("media_type = %q, want TEXT", gotForm["media_type"])
	}
	if gotForm["link_attachment"] != "https://rte.ie/news/1" {
		t.Errorf("link_attachment = %q", gotForm["link_attachment"])
	}
	if gotForm["topic_tag"] != "アイルランド生活" {
		t.Errorf("topic_tag = %q, want アイルランド生活", gotForm["topic_tag"])
	}
	if _, hasReply := gotForm["reply_to_id"]; hasReply {
		t.Error("reply_to_id must not be sent")
	}
}

func TestCreateContainerValidation(t *testing.T) {
	if _, err := NewClient("", "tok").CreateContainer(context.Background(), CreateContainerRequest{Text: "hi"}); err == nil {
		t.Error("expected error for missing user id")
	}
	if _, err := NewClient("u", "").CreateContainer(context.Background(), CreateContainerRequest{Text: "hi"}); err == nil {
		t.Error("expected error for missing token")
	}
	if _, err := NewClient("u", "tok").CreateContainer(context.Background(), CreateContainerRequest{Text: "   "}); err == nil {
		t.Error("expected error for empty text")
	}
}

func TestGetContainerStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1.0/c-1" || r.URL.Query().Get("fields") != "status,error_message" {
			t.Errorf("unexpected request: %s?%s", r.URL.Path, r.URL.RawQuery)
		}
		_, _ = io.WriteString(w, `{"id":"c-1","status":"FINISHED","error_message":""}`)
	}))
	defer srv.Close()

	c := NewClient("u", "tok", WithBaseURL(srv.URL))
	st, err := c.GetContainerStatus(context.Background(), "c-1")
	if err != nil {
		t.Fatal(err)
	}
	if st.Status != "FINISHED" || st.ID != "c-1" {
		t.Fatalf("unexpected status: %+v", st)
	}

	if _, err := NewClient("u", "").GetContainerStatus(context.Background(), "c-1"); err == nil {
		t.Error("expected error for missing token")
	}
	if _, err := c.GetContainerStatus(context.Background(), ""); err == nil {
		t.Error("expected error for empty container id")
	}
}

func TestPublishContainer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1.0/u1/threads_publish" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		if r.PostForm.Get("creation_id") != "c-1" {
			t.Errorf("creation_id = %q", r.PostForm.Get("creation_id"))
		}
		_, _ = io.WriteString(w, `{"id":"post-999"}`)
	}))
	defer srv.Close()

	c := NewClient("u1", "tok", WithBaseURL(srv.URL))
	postID, err := c.PublishContainer(context.Background(), "c-1")
	if err != nil {
		t.Fatal(err)
	}
	if postID != "post-999" {
		t.Errorf("postID = %q, want post-999", postID)
	}

	if _, err := NewClient("", "tok").PublishContainer(context.Background(), "c-1"); err == nil {
		t.Error("expected error for missing user id")
	}
	if _, err := NewClient("u1", "").PublishContainer(context.Background(), "c-1"); err == nil {
		t.Error("expected error for missing token")
	}
	if _, err := c.PublishContainer(context.Background(), ""); err == nil {
		t.Error("expected error for empty creation id")
	}
}

func TestGetRecentPostsParsesThreadsTimestamps(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1.0/u1/threads" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		if r.URL.Query().Get("fields") != "id,text,timestamp" || r.URL.Query().Get("limit") != "50" {
			t.Errorf("unexpected query: %s", r.URL.RawQuery)
		}
		_, _ = io.WriteString(w, `{"data":[
			{"id":"p1","text":"【速報】\nリード","timestamp":"2026-12-24T08:00:12+0000"},
			{"id":"p2","text":"【別件】\nリード","timestamp":"2026-07-15T13:30:00+0100"}
		]}`)
	}))
	defer srv.Close()

	c := NewClient("u1", "tok", WithBaseURL(srv.URL))
	posts, err := c.GetRecentPosts(context.Background(), 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(posts) != 2 {
		t.Fatalf("len(posts) = %d, want 2", len(posts))
	}
	want1 := time.Date(2026, 12, 24, 8, 0, 12, 0, time.UTC)
	if !posts[0].Timestamp.Equal(want1) {
		t.Errorf("posts[0].Timestamp = %v, want %v", posts[0].Timestamp, want1)
	}
	want2 := time.Date(2026, 7, 15, 12, 30, 0, 0, time.UTC)
	if !posts[1].Timestamp.Equal(want2) {
		t.Errorf("posts[1].Timestamp = %v, want %v", posts[1].Timestamp, want2)
	}
}

func TestAPIErrorClassificationAndTokenRedaction(t *testing.T) {
	const secretToken = "THQAA_SUPER_SECRET_TOKEN_987654321"

	t.Run("typed API error classification", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v1.0/u1/threads":
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"error":{"message":"Invalid link for `+secretToken+`","type":"OAuthException","code":100,"error_subcode":1,"error_user_msg":"bad url"}}`)
			case "/v1.0/c-auth":
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"error":{"message":"Expired token","type":"OAuthException","code":190}}`)
			case "/v1.0/c-500":
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = io.WriteString(w, "internal error "+secretToken)
			}
		}))
		defer srv.Close()

		c := NewClient("u1", secretToken, WithBaseURL(srv.URL))

		_, err := c.CreateContainer(context.Background(), CreateContainerRequest{Text: "hello"})
		var apiErr *APIError
		if !errors.As(err, &apiErr) || !apiErr.IsBadRequest() || apiErr.IsAuthError() || apiErr.IsRetryable() {
			t.Fatalf("unexpected apiErr for 400: %#v (err=%v)", apiErr, err)
		}
		if strings.Contains(err.Error(), secretToken) {
			t.Fatalf("access token leaked in API error: %s", err.Error())
		}

		_, err = c.GetContainerStatus(context.Background(), "c-auth")
		if !errors.As(err, &apiErr) || !apiErr.IsAuthError() || apiErr.IsBadRequest() {
			t.Fatalf("unexpected apiErr for code 190: %#v (err=%v)", apiErr, err)
		}

		_, err = c.GetContainerStatus(context.Background(), "c-500")
		if !errors.As(err, &apiErr) || !apiErr.IsRetryable() {
			t.Fatalf("unexpected apiErr for 500: %#v (err=%v)", apiErr, err)
		}
		if strings.Contains(err.Error(), secretToken) {
			t.Fatalf("access token leaked in raw 500 error: %s", err.Error())
		}
	})

	t.Run("network error never leaks access token in URL", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		c := NewClient("u1", secretToken, WithBaseURL("http://127.0.0.1:1"))
		_, err := c.GetRecentPosts(ctx, 50)
		if err == nil {
			t.Fatal("expected error")
		}
		if !errors.Is(err, context.Canceled) {
			t.Errorf("expected context.Canceled to be preserved, got %v", err)
		}
		if strings.Contains(err.Error(), secretToken) {
			t.Fatalf("access token leaked in network error: %s", err.Error())
		}
	})
}

func TestGetMeAndRefreshToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1.0/me":
			_, _ = io.WriteString(w, `{"id":"u1","username":"irishnews"}`)
		case "/refresh_access_token":
			_, _ = io.WriteString(w, `{"access_token":"new-tok","token_type":"bearer","expires_in":5184000}`)
		}
	}))
	defer srv.Close()

	c := NewClient("u1", "old-tok", WithBaseURL(srv.URL))
	me, err := c.GetMe(context.Background())
	if err != nil || me.Username != "irishnews" {
		t.Fatalf("GetMe = (%+v, %v)", me, err)
	}
	res, err := c.RefreshLongLivedToken(context.Background())
	if err != nil || res.AccessToken != "new-tok" {
		t.Fatalf("RefreshLongLivedToken = (%+v, %v)", res, err)
	}
}

func TestSanitizeTopicTagTruncatesTo50Runes(t *testing.T) {
	longTag := "#" + strings.Repeat("あ", 60)
	got := sanitizeTopicTag(longTag)
	if len([]rune(got)) != maxTopicTagRunes {
		t.Errorf("len(runes) = %d, want %d", len([]rune(got)), maxTopicTagRunes)
	}
}

func TestClientDecodeAndValidationEdgeCases(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1.0/u1/threads":
			if r.Method == http.MethodGet {
				_, _ = io.WriteString(w, `{"data":[{"id":"p1","text":"hi","timestamp":"not-a-time"}]}`)
				return
			}
			_, _ = io.WriteString(w, `{}`)
		case "/v1.0/u2/threads":
			_, _ = io.WriteString(w, `{"data":[{"id":"p1","text":"hi","timestamp":"2026-12-24T08:00:12Z"}]}`)
		case "/v1.0/bad-json":
			_, _ = io.WriteString(w, `{bad`)
		}
	}))
	defer srv.Close()

	c := NewClient("u1", "tok", WithBaseURL(srv.URL))
	if _, err := c.CreateContainer(context.Background(), CreateContainerRequest{Text: "hi"}); err == nil {
		t.Error("expected missing container id error")
	}
	if _, err := c.GetRecentPosts(context.Background(), 10); err == nil {
		t.Error("expected bad timestamp error")
	}
	if _, err := c.GetContainerStatus(context.Background(), "bad-json"); err == nil {
		t.Error("expected decode error")
	}
	if _, err := NewClient("", "tok").GetRecentPosts(context.Background(), 10); err == nil {
		t.Error("expected missing user id error")
	}
	if _, err := NewClient("u1", "").GetRecentPosts(context.Background(), 10); err == nil {
		t.Error("expected missing token error")
	}
	if _, err := NewClient("u1", "").GetMe(context.Background()); err == nil {
		t.Error("expected missing token error for GetMe")
	}
	if _, err := NewClient("u1", "").RefreshLongLivedToken(context.Background()); err == nil {
		t.Error("expected missing token error for RefreshLongLivedToken")
	}

	// RFC3339 fallback timestamp parsing
	c2 := NewClient("u2", "tok", WithBaseURL(srv.URL))
	posts, err := c2.GetRecentPosts(context.Background(), 10)
	if err != nil || len(posts) != 1 {
		t.Fatalf("expected RFC3339 fallback to succeed, got (%+v, %v)", posts, err)
	}

	if _, err := parseThreadsTimestamp(""); err == nil {
		t.Error("expected error for empty timestamp")
	}
	if c.redactError(nil) != nil {
		t.Error("expected nil from redactError(nil)")
	}
	plainErr := errors.New("plain")
	if c.redactError(plainErr) != plainErr {
		t.Error("expected plain error unchanged")
	}
	if NewClient("u1", "").redactString("abc") != "abc" {
		t.Error("expected unchanged string when token is empty")
	}
}
