package threads

import (
	"strings"
	"unicode/utf8"
)

const (
	maxReplyRunes           = 480
	maxSources              = 4
	maxLinksPerReply        = 4 // Threads allows at most 5 unique links per post.
	maxEntryRunesMargin     = 30
	maxRedirectURIRunes     = 150
	groundingRedirectMarker = "vertexaisearch.cloud.google.com/grounding-api-redirect/"
)

// SourceLink represents a resolved reference URL returned from news search.
type SourceLink struct {
	Title string
	URI   string
}

// BuildSourceReplies formats resolved source URLs into one or more Threads replies,
// staying safely within Threads' 500-character limit and 5-unique-links-per-post limit.
func BuildSourceReplies(sources []SourceLink, language string) []string {
	entries := filterSourceEntries(sources)
	if len(entries) == 0 {
		return nil
	}
	return packSourceReplies(entries, replyHeader(language))
}

func replyHeader(language string) string {
	if strings.EqualFold(strings.TrimSpace(language), "en") {
		return "🔗 Source links"
	}
	return "🔗 参考リンク（記事元）"
}

func filterSourceEntries(sources []SourceLink) []string {
	if len(sources) == 0 {
		return nil
	}

	var entries []string
	seenURI := make(map[string]struct{})
	seenDomain := make(map[string]struct{})

	for _, s := range sources {
		if len(entries) >= maxSources {
			break
		}

		uri := strings.TrimSpace(s.URI)
		if uri == "" {
			continue
		}
		if _, exists := seenURI[uri]; exists {
			continue
		}
		if strings.Contains(uri, groundingRedirectMarker) && utf8.RuneCountInString(uri) > maxRedirectURIRunes {
			continue
		}

		domain := strings.ToLower(strings.TrimSpace(s.Title))
		if domain != "" {
			if _, exists := seenDomain[domain]; exists {
				continue
			}
		}

		entry := "・" + uri
		if utf8.RuneCountInString(entry) > maxReplyRunes-maxEntryRunesMargin {
			continue
		}

		seenURI[uri] = struct{}{}
		if domain != "" {
			seenDomain[domain] = struct{}{}
		}
		entries = append(entries, entry)
	}
	return entries
}

func packSourceReplies(entries []string, header string) []string {
	var replies []string
	current := header
	linksInCurrent := 0

	for _, entry := range entries {
		candidate := current + "\n" + entry
		if linksInCurrent < maxLinksPerReply && utf8.RuneCountInString(candidate) <= maxReplyRunes {
			current = candidate
			linksInCurrent++
			continue
		}
		if current != header {
			replies = append(replies, current)
		}
		current = header + "\n" + entry
		linksInCurrent = 1
	}
	if current != header {
		replies = append(replies, current)
	}
	return replies
}
