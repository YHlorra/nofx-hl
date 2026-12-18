package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"nofx-hl/pkg/data"
	"nofx-hl/pkg/exec"
	"nofx-hl/pkg/quant"
	"nofx-hl/pkg/risk"
	"os"
	"sort"
	"time"

	"github.com/joho/godotenv"
)

func main() {
	_ = godotenv.Load()

	mode := flag.String("mode", "scan", "Mode: scan | status | testnet-check")
	testnet := flag.Bool("testnet", true, "Use Hyperliquid Testnet public/exchange endpoints")
	stockbee := flag.Float64("t2108", -1, "Optional Stockbee MM T2108 reading (0-100); -1 uses live Crypto-T2108")
	flag.Parse()

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	client := data.NewHyperliquidPublicClient(*testnet)
	assets, err := client.FetchMetaAndAssetCtxs(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to fetch Hyperliquid metaAndAssetCtxs: %v\n", err)
		os.Exit(1)
	}

	sort.Slice(assets, func(i, j int) bool { return assets[i].DayNtlVlmUSD > assets[j].DayNtlVlmUSD })

	switch *mode {
	case "status":
		breadth, _ := data.ComputeLiveCryptoT2108(ctx, client, assets, 20, *stockbee)
		out := map[string]any{
			"network":         map[bool]string{true: "HYPERLIQUID_TESTNET", false: "HYPERLIQUID_MAINNET"}[*testnet],
			"total_perps":     len(assets),
			"breadth":         breadth,
			"top5_by_volume":  assets[:minInt(5, len(assets))],
			"track_a_wallet":  maskAddr(os.Getenv("HL_TRACK_A_ADDRESS")),
			"track_b_wallet":  maskAddr(os.Getenv("HL_TRACK_B_ADDRESS")),
			"timestamp_utc":   time.Now().UTC().Format(time.RFC3339),
		}
		b, _ := json.MarshalIndent(out, "", "  ")
		fmt.Println(string(b))

	case "testnet-check":
		fmt.Printf("=== Hyperliquid Testnet E2E Check ===\n")
		fmt.Printf("Loaded %d perpetual contracts from %s\n", len(assets), client.InfoURL)
		coin := "BTC"
		l2, err := client.FetchL2Book(ctx, coin)
		if err != nil {
			fmt.Fprintf(os.Stderr, "L2Book error: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("%s Live L2: Mid=%.2f Spread=%.2fbps Top20Bid=$%.0f Top20Ask=$%.0f QueueImb=%.3f\n",
			coin, l2.MidPrice, l2.SpreadBps, l2.Top20BidUSD, l2.Top20AskUSD, l2.QueueImbalance)

		cloid := exec.DeterministicCloid(risk.TrackA, coin, "LONG", time.Now().UTC().Format("20060102-1504"))
		fmt.Printf("Deterministic cloid generated: %s\n", cloid)

	default: // "scan"
		breadth, _ := data.ComputeLiveCryptoT2108(ctx, client, assets, 20, *stockbee)
		fmt.Printf("Network: %s | Perps: %d | Crypto-T2108: %.1f%% (%d/%d > 40D SMA) | Tier: %s\n",
			map[bool]string{true: "TESTNET", false: "MAINNET"}[*testnet],
			len(assets), breadth.CryptoBreadth40Pct, breadth.CoinsAbove40DMA, breadth.EligibleCoins, breadth.Tier)

		topN := minInt(15, len(assets))
		cfg := quant.DefaultGateConfig()
		if *testnet {
			// Testnet has lower synthetic volume; adjust only volume floor for live testnet inspection
			cfg.MinDayVolUSD = 1_000_000
		}
		nowMs := time.Now().UnixMilli()
		start4H := time.Now().Add(-15 * 24 * time.Hour).UnixMilli()
		passed := 0
		for i := 0; i < topN; i++ {
			a := assets[i]
			l2, err := client.FetchL2Book(ctx, a.Coin)
			if err != nil {
				continue
			}
			c4h, err := client.FetchCandles(ctx, a.Coin, "4h", start4H, nowMs)
			if err != nil || len(c4h) < 20 {
				continue
			}
			atr := quant.ComputeATR(c4h, 14)
			garchVol := quant.AsymmetricGARCHVolPct(c4h)
			regime, trendP := quant.DetectHMMRegime(c4h, garchVol)
			htf := quant.AnalyzeHTFStructure(nil, c4h, atr)
			qm := quant.QuantMetrics{
				ATR4H:           atr,
				GARCH4HVolPct:   garchVol,
				HMMRegime:       regime,
				HMMTrendProb:    trendP,
				BayesPostPTrend: quant.TemperedBayesPosterior(0.5, []float64{trendP - 0.5}, 0.55),
				OIQuadrant:      quant.QuadNeutral,
				KyleLambdaPct:   float64(i) * 5.0,
				RollSpreadBps:   quant.ComputeRollSpreadBps(c4h, l2.SpreadBps),
			}
			dec := quant.EvaluateDeterministicGate(quant.GateInput{
				Asset:             a,
				L2:                l2,
				HTF:               htf,
				Quant:             qm,
				Breadth:           breadth,
				TargetNotionalUSD: 10000,
				HoursToMacroEvent: 12,
				Track:             "TRACK_A",
			}, cfg)
			status := "SLEEP (NO_TRADE)"
			if dec.Pass {
				status = "PASS -> " + dec.ProposedSide
				passed++
			}
			fmt.Printf("  %-6s | Px=%10.2f | Vol24h=$%9.0f | Spread=%5.2fbps | HMM=%-9s | %s %v\n",
				a.Coin, a.MarkPx, a.DayNtlVlmUSD, l2.SpreadBps, regime, status, dec.RejectReasons)
		}
		fmt.Printf("Scan complete: %d/%d passed deterministic gate (%.1f%% filtered out before LLM)\n",
			passed, topN, (1.0-float64(passed)/float64(topN))*100.0)
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maskAddr(a string) string {
	if len(a) < 10 {
		return "(not configured)"
	}
	return a[:6] + "..." + a[len(a)-4:]
}
