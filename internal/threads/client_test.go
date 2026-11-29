package threads

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPublishTextPostAndReply(t *testing.T) {
	var requests []struct {
		path      string
		mediaType string
		text      string
		topicTag  string
		replyToID string
		creation  string
		token     string
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Errorf("ParseForm: %v", err)
		}
		requests = append(requests, struct {
			path      string
			mediaType string
			text      string
			topicTag  string
			replyToID string
			creation  string
			token     string
		}{
			path:      r.URL.Path,
			mediaType: r.FormValue("media_type"),
			text:      r.FormValue("text"),
			topicTag:  r.FormValue("topic_tag"),
			replyToID: r.FormValue("reply_to_id"),
			creation:  r.FormValue("creation_id"),
			token:     r.FormValue("access_token"),
		})

		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1.0/user123/threads":
			_, _ = w.Write([]byte(`{"id":"container-1"}`))
		case "/v1.0/user123/threads_publish":
			_, _ = w.Write([]byte(`{"id":"post-1"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client := NewClient(
		"user123",
		"secret-token",
		WithBaseURL(srv.URL),
		WithHTTPClient(srv.Client()),
		WithPublishWait(0),
	)

	res, err := client.PublishTextPost(context.Background(), "Hello Ireland", "#アイルランド.生活&情報")
	if err != nil {
		t.Fatalf("PublishTextPost() error = %v", err)
	}
	if res.ContainerID != "container-1" || res.PostID != "post-1" {
		t.Fatalf("unexpected PublishResult: %+v", res)
	}
	if len(requests) != 2 {
		t.Fatalf("len(requests) = %d, want 2", len(requests))
	}
	if requests[0].topicTag != "アイルランド生活情報" {
		t.Errorf("topic_tag = %q, want %q", requests[0].topicTag, "アイルランド生活情報")
	}
	if requests[1].creation != "container-1" {
		t.Errorf("creation_id = %q, want %q", requests[1].creation, "container-1")
	}

	replyRes, err := client.PublishReplyPost(context.Background(), "post-1", "🔗 Source links")
	if err != nil {
		t.Fatalf("PublishReplyPost() error = %v", err)
	}
	if replyRes.PostID != "post-1" {
		t.Errorf("reply PostID = %q, want %q", replyRes.PostID, "post-1")
	}
	if requests[2].replyToID != "post-1" {
		t.Errorf("reply_to_id = %q, want %q", requests[2].replyToID, "post-1")
	}
	if requests[2].topicTag != "" {
		t.Errorf("reply topic_tag = %q, want empty", requests[2].topicTag)
	}
}

func TestPublishAPIErrorParsing(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{
			"error": {
				"message": "Invalid parameter",
				"type": "OAuthException",
				"code": 100,
				"error_subcode": 4279009,
				"error_user_msg": "Too many links"
			}
		}`))
	}))
	defer srv.Close()

	client := NewClient("user123", "tok", WithBaseURL(srv.URL), WithHTTPClient(srv.Client()), WithPublishWait(0))
	_, err := client.PublishTextPost(context.Background(), "body", "")
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	for _, want := range []string{"100/4279009", "OAuthException", "Invalid parameter", "Too many links"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q missing %q", err.Error(), want)
		}
	}
}

func TestGetMeAndRefreshToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1.0/me":
			_, _ = w.Write([]byte(`{"id":"u1","username":"ireland_bot"}`))
		case "/refresh_access_token":
			_, _ = w.Write([]byte(`{"access_token":"new-tok","token_type":"bearer","expires_in":5184000}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client := NewClient("u1", "old-tok", WithBaseURL(srv.URL), WithHTTPClient(srv.Client()))

	profile, err := client.GetMe(context.Background())
	if err != nil {
		t.Fatalf("GetMe() error = %v", err)
	}
	if profile.ID != "u1" || profile.Username != "ireland_bot" {
		t.Errorf("unexpected profile: %+v", profile)
	}

	refreshed, err := client.RefreshLongLivedToken(context.Background())
	if err != nil {
		t.Fatalf("RefreshLongLivedToken() error = %v", err)
	}
	if refreshed.AccessToken != "new-tok" || refreshed.ExpiresIn != 5184000 {
		t.Errorf("unexpected token refresh result: %+v", refreshed)
	}
}

func TestSanitizeTopicTag(t *testing.T) {
	longTag := strings.Repeat("あ", 60)
	tests := []struct {
		in   string
		want string
	}{
		{in: "  #アイルランド生活  ", want: "アイルランド生活"},
		{in: "News.Ireland & Dublin", want: "NewsIreland  Dublin"},
		{in: longTag, want: strings.Repeat("あ", 50)},
		{in: "   ", want: ""},
	}
	for _, tc := range tests {
		if got := sanitizeTopicTag(tc.in); got != tc.want {
			t.Errorf("sanitizeTopicTag(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
