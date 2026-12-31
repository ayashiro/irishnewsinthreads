package post

import (
	"strings"
	"testing"

	"threads-news/internal/firestore"
)

func TestFormat(t *testing.T) {
	t.Run("full item with headline lead and detail", func(t *testing.T) {
		got, ok := Format(firestore.Item{
			Headline: "クリスマスは運休",
			Lead:     "25日はバス、鉄道、Luasが終日止まります。",
			Detail:   "24日は最終便が早まり、26日も本数が減ります。",
		})
		if !ok {
			t.Fatal("expected ok=true")
		}
		want := "【クリスマスは運休】\n25日はバス、鉄道、Luasが終日止まります。\n\n24日は最終便が早まり、26日も本数が減ります。"
		if got != want {
			t.Errorf("got:\n%s\nwant:\n%s", got, want)
		}
	})

	t.Run("empty detail omits blank line", func(t *testing.T) {
		got, ok := Format(firestore.Item{
			Headline: "強風警報",
			Lead:     "西部に黄色の強風警報が出ています。",
			Detail:   "   ",
		})
		if !ok {
			t.Fatal("expected ok=true")
		}
		want := "【強風警報】\n西部に黄色の強風警報が出ています。"
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	})

	t.Run("missing headline or lead skips item", func(t *testing.T) {
		if _, ok := Format(firestore.Item{Headline: "", Lead: "lead"}); ok {
			t.Error("expected ok=false when headline is empty")
		}
		if _, ok := Format(firestore.Item{Headline: "headline", Lead: "  "}); ok {
			t.Error("expected ok=false when lead is empty")
		}
	})

	t.Run("drops detail when over 500 with emoji byte counting", func(t *testing.T) {
		// 125 emojis * 4 bytes = 500, plus headline/lead pushes over 500.
		got, ok := Format(firestore.Item{
			Headline: "見出し",
			Lead:     "リード文",
			Detail:   strings.Repeat("🚨", 125),
		})
		if !ok {
			t.Fatal("expected ok=true")
		}
		want := "【見出し】\nリード文"
		if got != want {
			t.Errorf("expected detail to be dropped, got %q", got)
		}
	})
}

func TestCharCount(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want int
	}{
		{"ascii and japanese", "【速報】abc", 7},
		{"4-byte emoji", "🚨", 4},
		{"3-byte misc symbol", "☀️", 6}, // ☀ (3) + VS16 (3)
		{"misc technical", "⏰", 3},
		{"mixed", "雨☔注意", 6}, // 雨(1) + ☔(3) + 注(1) + 意(1)
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := CharCount(tc.in); got != tc.want {
				t.Errorf("CharCount(%q) = %d, want %d", tc.in, got, tc.want)
			}
		})
	}
}

func TestFirstLine(t *testing.T) {
	if got := FirstLine("【見出し】\nリード文\n\n詳細"); got != "【見出し】" {
		t.Errorf("FirstLine = %q", got)
	}
	if got := FirstLine("【見出し】\r\nリード文"); got != "【見出し】" {
		t.Errorf("FirstLine CRLF = %q", got)
	}
	if got := FirstLine("  【単一行】  "); got != "【単一行】" {
		t.Errorf("FirstLine single = %q", got)
	}
}

func TestAppendURL(t *testing.T) {
	got, ok := AppendURL("【見出し】\nリード", "https://rte.ie/news/1")
	if !ok || got != "【見出し】\nリード\nhttps://rte.ie/news/1" {
		t.Fatalf("unexpected AppendURL: (%q, %v)", got, ok)
	}
	if _, ok := AppendURL("text", "   "); ok {
		t.Error("expected false for empty URL")
	}
	longText := strings.Repeat("あ", 490)
	if _, ok := AppendURL(longText, "https://example.com/article"); ok {
		t.Error("expected false when exceeding 500 characters")
	}
}

func TestVerifiedURL(t *testing.T) {
	cases := []struct {
		name string
		item firestore.Item
		want string
	}{
		{"verified https", firestore.Item{URL: "https://rte.ie/news", URLVerified: true}, "https://rte.ie/news"},
		{"verified http", firestore.Item{URL: " http://met.ie/warnings ", URLVerified: true}, "http://met.ie/warnings"},
		{"unverified", firestore.Item{URL: "https://rte.ie/news", URLVerified: false}, ""},
		{"empty url", firestore.Item{URL: "", URLVerified: true}, ""},
		{"javascript scheme", firestore.Item{URL: "javascript:alert(1)", URLVerified: true}, ""},
		{"missing host", firestore.Item{URL: "https:///path", URLVerified: true}, ""},
		{"invalid url", firestore.Item{URL: "://bad", URLVerified: true}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := VerifiedURL(tc.item); got != tc.want {
				t.Errorf("VerifiedURL = %q, want %q", got, tc.want)
			}
		})
	}
}
