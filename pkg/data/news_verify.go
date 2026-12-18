package data

import "strings"

// NewsItem represents a single macro or crypto catalyst report from an external source.
type NewsItem struct {
	EventID      string `json:"event_id"`
	Source       string `json:"source"`       // e.g. "reuters", "bloomberg", "sec_gov", "twitter_unverified"
	Trusted      bool   `json:"trusted"`      // Whether source is in the verified allowlist
	Headline     string `json:"headline"`
	Sentiment    string `json:"sentiment"` // "bullish", "bearish", "neutral"
	TimestampUTC string `json:"timestamp_utc"`
}

// VerifiedCatalyst is the sanitized summary allowed to enter the Main Strategy Agent.
type VerifiedCatalyst struct {
	Verified       bool     `json:"verified"`
	SourceCount    int      `json:"source_count"`
	Sources        []string `json:"sources"`
	Summary        string   `json:"summary"`
	RejectedReason string   `json:"rejected_reason,omitempty"`
}

// CrossVerifyNews enforces the anti-fake-news gate: at least 2 independent trusted sources
// must confirm the same EventID before the summary is passed to the LLM.
// Single-source or unverified breaking news is blocked to prevent fake-news panic liquidation.
func CrossVerifyNews(items []NewsItem) VerifiedCatalyst {
	if len(items) == 0 {
		return VerifiedCatalyst{Verified: false, RejectedReason: "no_catalyst"}
	}
	byEvent := make(map[string]map[string]NewsItem)
	for _, it := range items {
		if !it.Trusted {
			continue
		}
		src := strings.ToLower(strings.TrimSpace(it.Source))
		ev := strings.TrimSpace(it.EventID)
		if src == "" || ev == "" {
			continue
		}
		if byEvent[ev] == nil {
			byEvent[ev] = make(map[string]NewsItem)
		}
		byEvent[ev][src] = it
	}

	bestEvent := ""
	bestCount := 0
	for ev, srcs := range byEvent {
		if len(srcs) > bestCount {
			bestCount = len(srcs)
			bestEvent = ev
		}
	}
	if bestCount < 2 {
		return VerifiedCatalyst{
			Verified:       false,
			SourceCount:    bestCount,
			RejectedReason: "unverified_single_source_blocked",
		}
	}

	srcs := make([]string, 0, bestCount)
	headline := ""
	for src, it := range byEvent[bestEvent] {
		srcs = append(srcs, src)
		if headline == "" {
			headline = it.Headline
		}
	}
	return VerifiedCatalyst{
		Verified:    true,
		SourceCount: bestCount,
		Sources:     srcs,
		Summary:     headline,
	}
}
