package data

import (
	"context"
	"math"
	"sort"
	"time"
)

// BreadthTier implements the Stockbee Market Monitor T2108 (<20 / <10 / <5) throttle tiers.
type BreadthTier string

const (
	BreadthNormal  BreadthTier = "normal"
	BreadthBelow20 BreadthTier = "below_20" // Reduce short aggression & prep longs
	BreadthBelow10 BreadthTier = "below_10" // Pause new Track A shorts, prioritize Track B Q4 longs
	BreadthBelow5  BreadthTier = "below_5"  // Extreme capitulation: halt new shorts, scale out profitable shorts, prep major reversal
)

// BreadthSnapshot holds both US Stockbee MM T2108 and Hyperliquid Crypto-T2108 (% above 40D SMA).
type BreadthSnapshot struct {
	StockbeeT2108      float64     `json:"stockbee_t2108"` // -1 if unavailable/not supplied
	CryptoBreadth40Pct float64     `json:"crypto_breadth_40d_pct"`
	EffectiveBreadth   float64     `json:"effective_breadth_pct"`
	EligibleCoins      int         `json:"eligible_coins"`
	CoinsAbove40DMA    int         `json:"coins_above_40d_ma"`
	Tier               BreadthTier `json:"breadth_extreme_tier"`
	TrackAShortsPaused bool        `json:"track_a_shorts_paused"`
	ScaleOutShorts     bool        `json:"scale_out_profitable_shorts"`
	PrioritizeQ4Longs  bool        `json:"prioritize_q4_longs"`
	ComputedAtUTC      string      `json:"computed_at_utc"`
}

// ClassifyBreadth evaluates the effective breadth reading against the <20 / <10 / <5 rules.
// When both Stockbee T2108 (US equities) and Crypto-T2108 are present, the more extreme (lower)
// reading governs downside capitulation protection.
func ClassifyBreadth(stockbeeT2108, crypto40DPct float64) BreadthSnapshot {
	eff := crypto40DPct
	if stockbeeT2108 >= 0 && stockbeeT2108 <= 100 {
		if crypto40DPct < 0 || stockbeeT2108 < crypto40DPct {
			eff = stockbeeT2108
		}
	}
	snap := BreadthSnapshot{
		StockbeeT2108:      math.Round(stockbeeT2108*100) / 100,
		CryptoBreadth40Pct: math.Round(crypto40DPct*100) / 100,
		EffectiveBreadth:   math.Round(eff*100) / 100,
		Tier:               BreadthNormal,
		ComputedAtUTC:      time.Now().UTC().Format(time.RFC3339),
	}

	switch {
	case eff < 5.0:
		snap.Tier = BreadthBelow5
		snap.TrackAShortsPaused = true
		snap.ScaleOutShorts = true
		snap.PrioritizeQ4Longs = true
	case eff < 10.0:
		snap.Tier = BreadthBelow10
		snap.TrackAShortsPaused = true
		snap.PrioritizeQ4Longs = true
	case eff < 20.0:
		snap.Tier = BreadthBelow20
		snap.PrioritizeQ4Longs = true
	default:
		snap.Tier = BreadthNormal
	}
	return snap
}

// ComputeLiveCryptoT2108 calculates the real-time % of liquid Hyperliquid perps trading above their 40-day SMA.
// maxCoins caps API fan-out (e.g. top 25 most liquid perps by 24h notional volume).
func ComputeLiveCryptoT2108(ctx context.Context, client *HyperliquidPublicClient, assets []AssetContext, maxCoins int, stockbeeT2108 float64) (BreadthSnapshot, error) {
	if maxCoins <= 0 {
		maxCoins = 25
	}
	// Filter out dead/zero-volume assets and sort by 24h volume descending.
	eligible := make([]AssetContext, 0, len(assets))
	for _, a := range assets {
		if a.MarkPx > 0 && a.DayNtlVlmUSD > 0 {
			eligible = append(eligible, a)
		}
	}
	sort.Slice(eligible, func(i, j int) bool { return eligible[i].DayNtlVlmUSD > eligible[j].DayNtlVlmUSD })
	if len(eligible) > maxCoins {
		eligible = eligible[:maxCoins]
	}

	nowMs := time.Now().UnixMilli()
	startMs := time.Now().Add(-55 * 24 * time.Hour).UnixMilli()

	above := 0
	counted := 0
	for _, a := range eligible {
		candles, err := client.FetchCandles(ctx, a.Coin, "1d", startMs, nowMs)
		if err != nil || len(candles) < 40 {
			continue
		}
		// 40-day SMA of closes
		var sum float64
		for i := len(candles) - 40; i < len(candles); i++ {
			sum += candles[i].Close
		}
		sma40 := sum / 40.0
		lastClose := candles[len(candles)-1].Close
		counted++
		if lastClose > sma40 {
			above++
		}
	}

	pct := 50.0
	if counted > 0 {
		pct = (float64(above) / float64(counted)) * 100.0
	}
	snap := ClassifyBreadth(stockbeeT2108, pct)
	snap.EligibleCoins = counted
	snap.CoinsAbove40DMA = above
	return snap, nil
}
