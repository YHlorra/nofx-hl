package data

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"sort"
	"strconv"
	"time"
)

const (
	MainnetInfoURL = "https://api.hyperliquid.xyz/info"
	TestnetInfoURL = "https://api.hyperliquid-testnet.xyz/info"
	UserAgent      = "Mozilla/5.0 (compatible; Google-Agent; +https://developers.google.com/crawling/docs/crawlers-fetchers/google-agent)"
)

// AssetContext holds live public derivatives data from Hyperliquid metaAndAssetCtxs.
type AssetContext struct {
	Coin             string  `json:"coin"`
	SzDecimals       int     `json:"sz_decimals"`
	MaxLeverage      int     `json:"max_leverage"`
	MarkPx           float64 `json:"mark_px"`
	OraclePx         float64 `json:"oracle_px"`
	MidPx            float64 `json:"mid_px"`
	FundingHourly    float64 `json:"funding_hourly"`
	FundingAnnualPct float64 `json:"funding_annual_pct"`
	OpenInterest     float64 `json:"open_interest"`
	OpenInterestUSD  float64 `json:"open_interest_usd"`
	DayNtlVlmUSD     float64 `json:"day_ntl_vlm_usd"`
	ImpactBidPx      float64 `json:"impact_bid_px"`
	ImpactAskPx      float64 `json:"impact_ask_px"`
	ImpactSpreadBps  float64 `json:"impact_spread_bps"`
}

// Candle is a standard OHLCV bar from Hyperliquid candleSnapshot.
type Candle struct {
	OpenTime  int64   `json:"t"`
	CloseTime int64   `json:"T"`
	Open      float64 `json:"o"`
	High      float64 `json:"h"`
	Low       float64 `json:"l"`
	Close     float64 `json:"c"`
	Volume    float64 `json:"v"`
	Trades    int     `json:"n"`
}

// L2Level is one price level from Hyperliquid l2Book.
type L2Level struct {
	Price float64 `json:"px"`
	Size  float64 `json:"sz"`
	N     int     `json:"n"`
}

// L2Snapshot holds top-20 bids and asks plus derived microstructure fields.
type L2Snapshot struct {
	Coin            string    `json:"coin"`
	TimestampMs     int64     `json:"time"`
	Bids            []L2Level `json:"bids"`
	Asks            []L2Level `json:"asks"`
	BestBid         float64   `json:"best_bid"`
	BestAsk         float64   `json:"best_ask"`
	MidPrice        float64   `json:"mid_price"`
	SpreadBps       float64   `json:"spread_bps"`
	Top20BidUSD     float64   `json:"top20_bid_usd"`
	Top20AskUSD     float64   `json:"top20_ask_usd"`
	Microprice      float64   `json:"microprice"`
	MicropriceSkewB float64   `json:"microprice_skew_bps"`
	QueueImbalance  float64   `json:"queue_imbalance"`
}

// FundingPoint is one hourly funding observation from fundingHistory.
type FundingPoint struct {
	Coin        string  `json:"coin"`
	FundingRate float64 `json:"funding_rate"`
	Premium     float64 `json:"premium"`
	TimeMs      int64   `json:"time"`
}

// LiqMagnet represents an estimated liquidation cluster derived purely from public candles + OI.
type LiqMagnet struct {
	Price             float64 `json:"price"`
	Side              string  `json:"side"` // "long_liq_below" or "short_liq_above"
	RelativeIntensity float64 `json:"relative_intensity"`
	LeverageTier      int     `json:"leverage_tier"`
}

// HyperliquidPublicClient fetches 100% free public data from Hyperliquid Mainnet or Testnet.
type HyperliquidPublicClient struct {
	InfoURL    string
	HTTPClient *http.Client
}

func NewHyperliquidPublicClient(testnet bool) *HyperliquidPublicClient {
	url := MainnetInfoURL
	if testnet {
		url = TestnetInfoURL
	}
	return &HyperliquidPublicClient{
		InfoURL:    url,
		HTTPClient: &http.Client{Timeout: 15 * time.Second},
	}
}

func (c *HyperliquidPublicClient) postInfo(ctx context.Context, payload any) ([]byte, error) {
	b, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.InfoURL, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", UserAgent)

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("hyperliquid info %d: %s", resp.StatusCode, string(raw))
	}
	return raw, nil
}

// FetchMetaAndAssetCtxs returns all Hyperliquid perpetuals with live mark, OI, funding, and volume.
func (c *HyperliquidPublicClient) FetchMetaAndAssetCtxs(ctx context.Context) ([]AssetContext, error) {
	raw, err := c.postInfo(ctx, map[string]any{"type": "metaAndAssetCtxs"})
	if err != nil {
		return nil, err
	}
	var arr []json.RawMessage
	if err := json.Unmarshal(raw, &arr); err != nil || len(arr) < 2 {
		return nil, fmt.Errorf("unexpected metaAndAssetCtxs response")
	}

	var meta struct {
		Universe []struct {
			Name        string `json:"name"`
			SzDecimals  int    `json:"szDecimals"`
			MaxLeverage int    `json:"maxLeverage"`
		} `json:"universe"`
	}
	if err := json.Unmarshal(arr[0], &meta); err != nil {
		return nil, err
	}

	var ctxs []struct {
		Funding      string   `json:"funding"`
		OpenInterest string   `json:"openInterest"`
		DayNtlVlm    string   `json:"dayNtlVlm"`
		OraclePx     string   `json:"oraclePx"`
		MarkPx       string   `json:"markPx"`
		MidPx        *string  `json:"midPx"`
		ImpactPxs    []string `json:"impactPxs"`
	}
	if err := json.Unmarshal(arr[1], &ctxs); err != nil {
		return nil, err
	}

	n := len(meta.Universe)
	if len(ctxs) < n {
		n = len(ctxs)
	}
	out := make([]AssetContext, 0, n)
	for i := 0; i < n; i++ {
		u := meta.Universe[i]
		cx := ctxs[i]
		mark := parseFloat(cx.MarkPx)
		oracle := parseFloat(cx.OraclePx)
		mid := mark
		if cx.MidPx != nil && *cx.MidPx != "" {
			mid = parseFloat(*cx.MidPx)
		}
		oi := parseFloat(cx.OpenInterest)
		funding := parseFloat(cx.Funding)
		vlm := parseFloat(cx.DayNtlVlm)
		var impBid, impAsk, impSpreadBps float64
		if len(cx.ImpactPxs) >= 2 {
			impBid = parseFloat(cx.ImpactPxs[0])
			impAsk = parseFloat(cx.ImpactPxs[1])
			if mark > 0 && impAsk > impBid && impBid > 0 {
				impSpreadBps = ((impAsk - impBid) / mark) * 10000.0
			}
		}
		out = append(out, AssetContext{
			Coin:             u.Name,
			SzDecimals:       u.SzDecimals,
			MaxLeverage:      u.MaxLeverage,
			MarkPx:           mark,
			OraclePx:         oracle,
			MidPx:            mid,
			FundingHourly:    funding,
			FundingAnnualPct: funding * 24.0 * 365.0 * 100.0,
			OpenInterest:     oi,
			OpenInterestUSD:  oi * mark,
			DayNtlVlmUSD:     vlm,
			ImpactBidPx:      impBid,
			ImpactAskPx:      impAsk,
			ImpactSpreadBps:  impSpreadBps,
		})
	}
	return out, nil
}

// FetchCandles retrieves OHLCV candles for a coin and interval (e.g. "1w", "1d", "4h", "15m", "5m").
func (c *HyperliquidPublicClient) FetchCandles(ctx context.Context, coin, interval string, startTimeMs, endTimeMs int64) ([]Candle, error) {
	payload := map[string]any{
		"type": "candleSnapshot",
		"req": map[string]any{
			"coin":      coin,
			"interval":  interval,
			"startTime": startTimeMs,
			"endTime":   endTimeMs,
		},
	}
	raw, err := c.postInfo(ctx, payload)
	if err != nil {
		return nil, err
	}
	var rawCandles []struct {
		T  int64  `json:"t"`
		TE int64  `json:"T"`
		O  string `json:"o"`
		H  string `json:"h"`
		L  string `json:"l"`
		C  string `json:"c"`
		V  string `json:"v"`
		N  int    `json:"n"`
	}
	if err := json.Unmarshal(raw, &rawCandles); err != nil {
		return nil, err
	}
	out := make([]Candle, 0, len(rawCandles))
	for _, rc := range rawCandles {
		out = append(out, Candle{
			OpenTime:  rc.T,
			CloseTime: rc.TE,
			Open:      parseFloat(rc.O),
			High:      parseFloat(rc.H),
			Low:       parseFloat(rc.L),
			Close:     parseFloat(rc.C),
			Volume:    parseFloat(rc.V),
			Trades:    rc.N,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].OpenTime < out[j].OpenTime })
	return out, nil
}

// FetchL2Book fetches the live 20-level order book and computes top-20 depth, spread, microprice, and queue imbalance.
func (c *HyperliquidPublicClient) FetchL2Book(ctx context.Context, coin string) (*L2Snapshot, error) {
	raw, err := c.postInfo(ctx, map[string]any{
		"type": "l2Book",
		"coin": coin,
	})
	if err != nil {
		return nil, err
	}
	var resp struct {
		Coin   string `json:"coin"`
		Time   int64  `json:"time"`
		Levels [][]struct {
			Px string `json:"px"`
			Sz string `json:"sz"`
			N  int    `json:"n"`
		} `json:"levels"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, err
	}
	if len(resp.Levels) < 2 || len(resp.Levels[0]) == 0 || len(resp.Levels[1]) == 0 {
		return nil, fmt.Errorf("empty l2Book for %s", coin)
	}
	snap := &L2Snapshot{
		Coin:        coin,
		TimestampMs: resp.Time,
	}
	for i, l := range resp.Levels[0] {
		if i >= 20 {
			break
		}
		px, sz := parseFloat(l.Px), parseFloat(l.Sz)
		snap.Bids = append(snap.Bids, L2Level{Price: px, Size: sz, N: l.N})
		snap.Top20BidUSD += px * sz
	}
	for i, l := range resp.Levels[1] {
		if i >= 20 {
			break
		}
		px, sz := parseFloat(l.Px), parseFloat(l.Sz)
		snap.Asks = append(snap.Asks, L2Level{Price: px, Size: sz, N: l.N})
		snap.Top20AskUSD += px * sz
	}
	snap.BestBid = snap.Bids[0].Price
	snap.BestAsk = snap.Asks[0].Price
	snap.MidPrice = (snap.BestBid + snap.BestAsk) / 2.0
	if snap.MidPrice > 0 {
		snap.SpreadBps = ((snap.BestAsk - snap.BestBid) / snap.MidPrice) * 10000.0
	}
	bSz, aSz := snap.Bids[0].Size, snap.Asks[0].Size
	if bSz+aSz > 0 {
		snap.Microprice = (snap.BestBid*aSz + snap.BestAsk*bSz) / (bSz + aSz)
		snap.QueueImbalance = (bSz - aSz) / (bSz + aSz)
		if snap.MidPrice > 0 {
			snap.MicropriceSkewB = ((snap.Microprice - snap.MidPrice) / snap.MidPrice) * 10000.0
		}
	}
	return snap, nil
}

// FetchFundingHistory retrieves hourly funding observations starting from startTimeMs.
func (c *HyperliquidPublicClient) FetchFundingHistory(ctx context.Context, coin string, startTimeMs int64) ([]FundingPoint, error) {
	raw, err := c.postInfo(ctx, map[string]any{
		"type":      "fundingHistory",
		"coin":      coin,
		"startTime": startTimeMs,
	})
	if err != nil {
		return nil, err
	}
	var items []struct {
		Coin        string `json:"coin"`
		FundingRate string `json:"fundingRate"`
		Premium     string `json:"premium"`
		Time        int64  `json:"time"`
	}
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, err
	}
	out := make([]FundingPoint, 0, len(items))
	for _, it := range items {
		out = append(out, FundingPoint{
			Coin:        it.Coin,
			FundingRate: parseFloat(it.FundingRate),
			Premium:     parseFloat(it.Premium),
			TimeMs:      it.Time,
		})
	}
	return out, nil
}

// EstimateLiquidationMagnets builds an open-source liquidation heatmap magnet approximation
// from recent candles + open interest across standard leverage tiers (10x, 25x, 50x) without paid APIs.
func EstimateLiquidationMagnets(candles []Candle, currentPrice float64) (below []LiqMagnet, above []LiqMagnet) {
	if len(candles) == 0 || currentPrice <= 0 {
		return nil, nil
	}
	// Weight recent 30 bars by volume to find high-turnover entry nodes.
	start := 0
	if len(candles) > 30 {
		start = len(candles) - 30
	}
	window := candles[start:]
	var totalVol float64
	for _, cd := range window {
		totalVol += cd.Volume
	}
	if totalVol <= 0 {
		return nil, nil
	}

	type bucket struct {
		priceSum float64
		weight   float64
		tier     int
	}
	belowBuckets := make(map[int]*bucket)
	aboveBuckets := make(map[int]*bucket)
	tiers := []struct {
		lev    int
		weight float64
		mmr    float64
	}{
		{10, 0.45, 0.005},
		{25, 0.35, 0.005},
		{50, 0.20, 0.005},
	}

	binSize := currentPrice * 0.005 // 0.5% price bins
	for _, cd := range window {
		anchor := (cd.High + cd.Low + cd.Close) / 3.0
		vShare := cd.Volume / totalVol
		for _, t := range tiers {
			liqDist := (1.0 / float64(t.lev)) - t.mmr
			longLiq := anchor * (1.0 - liqDist)
			shortLiq := anchor * (1.0 + liqDist)
			w := vShare * t.weight

			if longLiq < currentPrice*0.997 && longLiq > currentPrice*0.80 {
				bin := int(math.Floor(longLiq / binSize))
				if belowBuckets[bin] == nil {
					belowBuckets[bin] = &bucket{tier: t.lev}
				}
				belowBuckets[bin].priceSum += longLiq * w
				belowBuckets[bin].weight += w
			}
			if shortLiq > currentPrice*1.003 && shortLiq < currentPrice*1.20 {
				bin := int(math.Floor(shortLiq / binSize))
				if aboveBuckets[bin] == nil {
					aboveBuckets[bin] = &bucket{tier: t.lev}
				}
				aboveBuckets[bin].priceSum += shortLiq * w
				aboveBuckets[bin].weight += w
			}
		}
	}

	extractTop := func(m map[int]*bucket, side string) []LiqMagnet {
		res := make([]LiqMagnet, 0, len(m))
		maxW := 0.0
		for _, b := range m {
			if b.weight > maxW {
				maxW = b.weight
			}
		}
		if maxW <= 0 {
			return nil
		}
		for _, b := range m {
			res = append(res, LiqMagnet{
				Price:             b.priceSum / b.weight,
				Side:              side,
				RelativeIntensity: math.Round((b.weight/maxW)*100) / 100.0,
				LeverageTier:      b.tier,
			})
		}
		sort.Slice(res, func(i, j int) bool { return res[i].RelativeIntensity > res[j].RelativeIntensity })
		if len(res) > 2 {
			res = res[:2]
		}
		return res
	}

	return extractTop(belowBuckets, "long_liq_below"), extractTop(aboveBuckets, "short_liq_above")
}

func parseFloat(s string) float64 {
	v, _ := strconv.ParseFloat(s, 64)
	return v
}
