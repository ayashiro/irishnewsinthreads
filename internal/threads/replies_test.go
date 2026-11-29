package threads

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestBuildSourceRepliesJapaneseAndDeduplication(t *testing.T) {
	sources := []SourceLink{
		{Title: "rte.ie", URI: "https://www.rte.ie/news/1"},
		{Title: "RTE.IE", URI: "https://www.rte.ie/news/2"}, // duplicate domain
		{Title: "", URI: "https://www.rte.ie/news/1"},       // duplicate URI
		{Title: "irishtimes.com", URI: "https://www.irishtimes.com/a"},
		{Title: "met.ie", URI: "https://www.met.ie/warnings"},
		{Title: "thejournal.ie", URI: "https://www.thejournal.ie/b"},
		{Title: "extra.ie", URI: "https://extra.ie/ignored-fifth"}, // exceeds maxSources=4
	}

	replies := BuildSourceReplies(sources, "ja")
	if len(replies) != 1 {
		t.Fatalf("len(replies) = %d, want 1 (%v)", len(replies), replies)
	}

	want := strings.Join([]string{
		"🔗 参考リンク（記事元）",
		"・https://www.rte.ie/news/1",
		"・https://www.irishtimes.com/a",
		"・https://www.met.ie/warnings",
		"・https://www.thejournal.ie/b",
	}, "\n")

	if replies[0] != want {
		t.Errorf("replies[0] =\n%s\nwant:\n%s", replies[0], want)
	}
}

func TestBuildSourceRepliesEnglishAndFiltering(t *testing.T) {
	longRedirect := "https://vertexaisearch.cloud.google.com/grounding-api-redirect/" + strings.Repeat("a", 120)
	overlongURL := "https://example.com/" + strings.Repeat("x", 460)

	sources := []SourceLink{
		{Title: "redirect", URI: longRedirect},
		{Title: "example.com", URI: overlongURL},
		{Title: "example.com", URI: "https://example.com/short"}, // same domain as skipped overlong URL, should still be kept
	}

	replies := BuildSourceReplies(sources, "en")
	if len(replies) != 1 {
		t.Fatalf("len(replies) = %d, want 1 (%v)", len(replies), replies)
	}
	want := "🔗 Source links\n・https://example.com/short"
	if replies[0] != want {
		t.Errorf("replies[0] = %q, want %q", replies[0], want)
	}
}

func TestBuildSourceRepliesSplitsWhenExceedingMaxRunes(t *testing.T) {
	longA := "https://a.example.com/" + strings.Repeat("a", 200)
	longB := "https://b.example.com/" + strings.Repeat("b", 200)
	longC := "https://c.example.com/" + strings.Repeat("c", 200)

	sources := []SourceLink{
		{Title: "a.example.com", URI: longA},
		{Title: "b.example.com", URI: longB},
		{Title: "c.example.com", URI: longC},
	}

	replies := BuildSourceReplies(sources, "en")
	if len(replies) != 2 {
		t.Fatalf("len(replies) = %d, want 2", len(replies))
	}
	for i, r := range replies {
		if utf8.RuneCountInString(r) > maxReplyRunes {
			t.Errorf("replies[%d] exceeds maxReplyRunes: %d", i, utf8.RuneCountInString(r))
		}
	}
}

func TestBuildSourceRepliesEmpty(t *testing.T) {
	if got := BuildSourceReplies(nil, "ja"); got != nil {
		t.Errorf("BuildSourceReplies(nil) = %v, want nil", got)
	}
}
