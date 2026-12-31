// Package post formats collector news items into Threads posts and validates URLs.
package post

import (
	"net/url"
	"strings"
	"unicode/utf8"

	"threads-news/internal/firestore"
)

// MaxLength is the maximum character count Threads allows in a text post.
const MaxLength = 500

// HeadlineLine formats a headline wrapped in Japanese lenticular brackets.
func HeadlineLine(headline string) string {
	return "【" + strings.TrimSpace(headline) + "】"
}

// FirstLine returns the trimmed first line of a post text.
func FirstLine(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if idx := strings.IndexByte(text, '\n'); idx >= 0 {
		return strings.TrimSpace(text[:idx])
	}
	return strings.TrimSpace(text)
}

// CharCount returns the Threads character count for s, counting emoji runes by
// their UTF-8 byte length and all other runes as 1.
func CharCount(s string) int {
	count := 0
	for _, r := range s {
		if isEmojiRune(r) {
			count += utf8.RuneLen(r)
		} else {
			count++
		}
	}
	return count
}

func isEmojiRune(r rune) bool {
	switch {
	case r >= 0x1F000:
		return true
	case r >= 0x2600 && r <= 0x27BF:
		return true
	case r >= 0x2300 && r <= 0x23FF:
		return true
	case r == 0x200D || r == 0xFE0F || r == 0x20E3:
		return true
	default:
		return false
	}
}

// Format builds the Threads post text for a collector news item.
// It returns ("", false) when headline or lead is empty.
// If the full text exceeds MaxLength, the detail paragraph is dropped.
func Format(item firestore.Item) (string, bool) {
	headline := strings.TrimSpace(item.Headline)
	lead := strings.TrimSpace(item.Lead)
	detail := strings.TrimSpace(item.Detail)

	if headline == "" || lead == "" {
		return "", false
	}

	base := HeadlineLine(headline) + "\n" + lead
	if detail == "" {
		return base, true
	}

	full := base + "\n\n" + detail
	if CharCount(full) > MaxLength {
		return base, true
	}
	return full, true
}

// AppendURL appends rawURL on its own last line if the result fits within MaxLength.
func AppendURL(text, rawURL string) (string, bool) {
	u := strings.TrimSpace(rawURL)
	if u == "" {
		return "", false
	}
	candidate := text + "\n" + u
	if CharCount(candidate) > MaxLength {
		return "", false
	}
	return candidate, true
}

// VerifiedURL returns the item's URL if URLVerified is true and the URL is a valid
// http or https URL; otherwise it returns an empty string.
func VerifiedURL(item firestore.Item) string {
	if !item.URLVerified {
		return ""
	}
	raw := strings.TrimSpace(item.URL)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}
	return raw
}
