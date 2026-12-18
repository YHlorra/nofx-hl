package risk

import (
	"nofx-hl/pkg/data"
	"testing"
	"time"
)

func TestFirewall_AntiSweepAndMagnetAvoidance(t *testing.T) {
	fw := NewFirewall(DefaultFirewallConfig())
	now := time.Now().UTC()

	res := fw.ComputeAndApproveSizing(SizingRequest{
		Track:              TrackA,
		Coin:               "BTC",
		Side:               "LONG",
		Tier:               "A",
		EntryPrice:         95000,
		InvalidationPrice:  92000,
		TargetPrice:        110000,
		ATR:                1600,
		GARCHVolPrice:      1600,
		LiqBelow:           []data.LiqMagnet{{Price: 90750, Side: "long_liq_below", RelativeIntensity: 0.90}},
		PoolEquityUSD:      80000,
		AccountPeakEquity:  100000,
		CurrentTotalEquity: 100000,
		RedTeamSizeScale:   1.0,
	}, now)

	if !res.Approved {
		t.Fatalf("expected approved trade, got reject: %s", res.RejectReason)
	}
	if !res.MagnetAvoided {
		t.Fatalf("expected stop loss to shift outside bright yellow liquidation magnet")
	}
	if res.StopLossPrice >= 90750 {
		t.Fatalf("stop loss %.2f should be pushed below magnet 90750", res.StopLossPrice)
	}
	if res.ImpliedLeverage > 3.0 {
		t.Fatalf("Track A leverage %.2f exceeded 3x hard cap", res.ImpliedLeverage)
	}
}

func TestFirewall_TrackBTiltLockAndIsolation(t *testing.T) {
	fw := NewFirewall(DefaultFirewallConfig())
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)

	fw.RecordTrackBResult(-0.25, now)
	fw.RecordTrackBResult(-0.25, now.Add(5*time.Minute))
	locked := fw.RecordTrackBResult(-0.25, now.Add(10*time.Minute))
	if !locked || !fw.IsTrackBLocked(now.Add(15*time.Minute)) {
		t.Fatalf("expected Track B to lock after 3 losses / -0.75%%")
	}
	if fw.IsTrackBLocked(now.Add(13 * time.Hour)) {
		t.Fatalf("expected Track B to unlock after UTC 00:00")
	}
}

func TestFirewall_DrawdownLadderAndGlobalHalt(t *testing.T) {
	fw := NewFirewall(DefaultFirewallConfig())
	now := time.Now().UTC()

	// -6% drawdown -> 0.5x scale
	rHalf := fw.ComputeAndApproveSizing(SizingRequest{
		Track: TrackA, Coin: "ETH", Side: "LONG", EntryPrice: 3000, InvalidationPrice: 2850, TargetPrice: 3600,
		ATR: 60, PoolEquityUSD: 75000, AccountPeakEquity: 100000, CurrentTotalEquity: 94000, RedTeamSizeScale: 1.0,
	}, now)
	if !rHalf.Approved || rHalf.DrawdownScale != 0.50 {
		t.Fatalf("expected 0.50 drawdown scale at -6%%, got approved=%v scale=%.2f", rHalf.Approved, rHalf.DrawdownScale)
	}

	// -15.5% drawdown -> global halt
	rHalt := fw.ComputeAndApproveSizing(SizingRequest{
		Track: TrackA, Coin: "ETH", Side: "LONG", EntryPrice: 3000, InvalidationPrice: 2850, TargetPrice: 3600,
		ATR: 60, PoolEquityUSD: 68000, AccountPeakEquity: 100000, CurrentTotalEquity: 84500, RedTeamSizeScale: 1.0,
	}, now)
	if rHalt.Approved {
		t.Fatalf("expected global halt at -15.5%% drawdown")
	}
}

func TestTrailingStop_NonRepaintingHL(t *testing.T) {
	tm := NewTrailingStopManager(true, 100.0, 96.0) // 1R = 4.0
	// Bar 1: small move +1R -> MUST NOT move to breakeven early!
	tp, sl, hit := tm.OnCandleClose(data.Candle{Open: 100, High: 104, Low: 99, Close: 103.5}, 2.0)
	if tp || hit || sl != 96.0 {
		t.Fatalf("should NOT move to breakeven at +1R, got sl=%.2f", sl)
	}
	// Bar 2: hits +2R (108) -> takes 30% partial TP and moves stop to breakeven
	tp, sl, hit = tm.OnCandleClose(data.Candle{Open: 103.5, High: 108.5, Low: 103, Close: 107.5}, 2.0)
	if !tp || hit || sl < 100.0 {
		t.Fatalf("expected 30%% partial TP and breakeven at +2R, got tp=%v sl=%.2f", tp, sl)
	}
	// Bar 3: pullback >= 0.75x ATR (1.5) to 105.0
	tm.OnCandleClose(data.Candle{Open: 107.5, High: 107.5, Low: 105.0, Close: 105.5}, 2.0)
	// Bar 4: body close breaks prior swing high 108.5 -> locks Confirmed HL = 105.0, trails to 105.0 - 0.5*2 = 104.0
	_, sl, _ = tm.OnCandleClose(data.Candle{Open: 105.5, High: 110.0, Low: 105.2, Close: 109.5}, 2.0)
	if sl != 104.0 {
		t.Fatalf("expected non-repainting HL trail to 104.0, got %.2f", sl)
	}
}
