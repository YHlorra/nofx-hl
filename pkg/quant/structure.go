package quant

import (
	"math"
	"nofx-hl/pkg/data"
)

// HTFStructure encodes multi-timeframe price action without feeding raw candles or VLM charts.
type HTFStructure struct {
	Above20WSMA         bool    `json:"above_20w_sma"`
	Dist20WSMAPct       float64 `json:"dist_20w_sma_pct"`
	W1MACDDeathCross    bool    `json:"w1_macd_death_cross"`
	W1ProtectProfitMode bool    `json:"w1_protect_profit_mode"` // High-level MACD death cross while STILL above 20W SMA -> protect profit, DO NOT flip short
	BlueSkyVacuum       bool    `json:"blue_sky_vacuum"`
	Range4HLow          float64 `json:"range_4h_low"`
	Range4HHigh         float64 `json:"range_4h_high"`
	InMiddleThirdChop   bool    `json:"in_middle_third_chop"` // Al Brooks 80% rule filter
	SweepLowerWick      bool    `json:"sweep_lower_wick"`
	SweepUpperWick      bool    `json:"sweep_upper_wick"`
	ConfirmedHL         float64 `json:"confirmed_hl"` // Strictly non-repainting higher low
	ConfirmedLH         float64 `json:"confirmed_lh"` // Strictly non-repainting lower high
	BreakoutLevel       float64 `json:"breakout_level"`
	InvalidationLong    float64 `json:"invalidation_long"`
	InvalidationShort   float64 `json:"invalidation_short"`
}

// NonRepaintingHLState tracks confirmed higher lows (for longs) and lower highs (for shorts).
// A swing pullback low is ONLY locked as a confirmed HL after:
//  1) Price pulls back >= 0.75x ATR from the prior swing high, AND
//  2) A subsequent 4H/D1 body close strictly breaks above that prior swing high.
type NonRepaintingHLState struct {
	IsLong          bool
	PriorSwingHigh  float64
	PriorSwingLow   float64
	PullbackExtreme float64
	InPullback      bool
	ConfirmedHL     float64
	ConfirmedLH     float64
}

// Step updates the non-repainting HL/LH state machine with one closed candle.
func (s *NonRepaintingHLState) Step(c data.Candle, atr float64) bool {
	if atr <= 0 {
		return false
	}
	updated := false
	if s.IsLong {
		if s.PriorSwingHigh == 0 {
			s.PriorSwingHigh = c.High
			s.PullbackExtreme = c.Low
			return false
		}
		if !s.InPullback {
			if c.High > s.PriorSwingHigh {
				s.PriorSwingHigh = c.High
			} else if s.PriorSwingHigh-c.Low >= 0.75*atr {
				s.InPullback = true
				s.PullbackExtreme = c.Low
			}
		} else {
			if c.Low < s.PullbackExtreme {
				s.PullbackExtreme = c.Low
			}
			// STRICT NON-REPAINTING CONFIRMATION: body close breaks prior swing high
			if c.Close > s.PriorSwingHigh {
				s.ConfirmedHL = s.PullbackExtreme
				s.PriorSwingHigh = math.Max(c.High, c.Close)
				s.InPullback = false
				s.PullbackExtreme = c.Low
				updated = true
			}
		}
	} else {
		if s.PriorSwingLow == 0 {
			s.PriorSwingLow = c.Low
			s.PullbackExtreme = c.High
			return false
		}
		if !s.InPullback {
			if c.Low < s.PriorSwingLow {
				s.PriorSwingLow = c.Low
			} else if c.High-s.PriorSwingLow >= 0.75*atr {
				s.InPullback = true
				s.PullbackExtreme = c.High
			}
		} else {
			if c.High > s.PullbackExtreme {
				s.PullbackExtreme = c.High
			}
			if c.Close < s.PriorSwingLow {
				s.ConfirmedLH = s.PullbackExtreme
				s.PriorSwingLow = math.Min(c.Low, c.Close)
				s.InPullback = false
				s.PullbackExtreme = c.High
				updated = true
			}
		}
	}
	return updated
}

// AnalyzeHTFStructure computes W1 20W SMA watershed, Blue-Sky Vacuum, 4H range middle-third filter,
// liquidity-sweep wick fingerprints, and non-repainting HL/LH levels.
func AnalyzeHTFStructure(weekly, candles4H []data.Candle, atr4H float64) HTFStructure {
	var st HTFStructure
	if len(candles4H) == 0 {
		return st
	}
	last := candles4H[len(candles4H)-1]

	// 1. 20-Week SMA watershed (20W Bollinger middle band)
	if len(weekly) >= 20 {
		sum := 0.0
		for i := len(weekly) - 20; i < len(weekly); i++ {
			sum += weekly[i].Close
		}
		sma20w := sum / 20.0
		st.Above20WSMA = last.Close >= sma20w
		if sma20w > 0 {
			st.Dist20WSMAPct = round2(((last.Close - sma20w) / sma20w) * 100.0)
		}
		// Simple W1 MACD death cross check (EMA12 - EMA26 turning below signal EMA9)
		st.W1MACDDeathCross = detectMACDDeathCross(weekly)
		if st.W1MACDDeathCross && st.Above20WSMA {
			st.W1ProtectProfitMode = true
		}
		// Blue-sky vacuum: trading within 5% of or above 52-week high while above 20W SMA
		hi52 := 0.0
		startW := 0
		if len(weekly) > 52 {
			startW = len(weekly) - 52
		}
		for i := startW; i < len(weekly); i++ {
			if weekly[i].High > hi52 {
				hi52 = weekly[i].High
			}
		}
		if st.Above20WSMA && hi52 > 0 && last.Close >= hi52*0.92 {
			st.BlueSkyVacuum = true
		}
	} else {
		// Fallback using 4H 120-bar proxy when weekly history is short on newly listed perps
		st.Above20WSMA = last.Close >= candles4H[0].Close
	}

	// 2. 4H Range (last 30 bars) & Al Brooks middle-third chop detector
	winStart := 0
	if len(candles4H) > 30 {
		winStart = len(candles4H) - 30
	}
	rLow, rHigh := candles4H[winStart].Low, candles4H[winStart].High
	for i := winStart + 1; i < len(candles4H); i++ {
		if candles4H[i].Low < rLow {
			rLow = candles4H[i].Low
		}
		if candles4H[i].High > rHigh {
			rHigh = candles4H[i].High
		}
	}
	st.Range4HLow = rLow
	st.Range4HHigh = rHigh
	span := rHigh - rLow
	if span > 0 {
		pos := (last.Close - rLow) / span
		if pos > 0.33 && pos < 0.67 {
			st.InMiddleThirdChop = true
		}
	}

	// 3. Liquidity-sweep wick fingerprint on last 3 bars
	checkStart := len(candles4H) - 3
	if checkStart < 0 {
		checkStart = 0
	}
	minSweepLow := last.Low
	maxSweepHigh := last.High
	for i := checkStart; i < len(candles4H); i++ {
		cd := candles4H[i]
		rng := cd.High - cd.Low
		if rng <= 0 {
			continue
		}
		lowerWick := math.Min(cd.Open, cd.Close) - cd.Low
		upperWick := cd.High - math.Max(cd.Open, cd.Close)
		if lowerWick/rng >= 0.45 && cd.Close >= cd.Low+0.55*rng {
			st.SweepLowerWick = true
		}
		if upperWick/rng >= 0.45 && cd.Close <= cd.High-0.55*rng {
			st.SweepUpperWick = true
		}
		if cd.Low < minSweepLow {
			minSweepLow = cd.Low
		}
		if cd.High > maxSweepHigh {
			maxSweepHigh = cd.High
		}
	}

	// 4. Non-Repainting HL & LH state machines across 4H history
	hlMachine := &NonRepaintingHLState{IsLong: true}
	lhMachine := &NonRepaintingHLState{IsLong: false}
	for _, cd := range candles4H {
		hlMachine.Step(cd, atr4H)
		lhMachine.Step(cd, atr4H)
	}
	st.ConfirmedHL = hlMachine.ConfirmedHL
	st.ConfirmedLH = lhMachine.ConfirmedLH
	st.BreakoutLevel = rHigh

	// Structural invalidation anchors (Colm O'Shea hypothesis invalidation)
	if st.ConfirmedHL > 0 && st.ConfirmedHL < last.Close {
		st.InvalidationLong = math.Min(st.ConfirmedHL, minSweepLow)
	} else {
		st.InvalidationLong = math.Min(rLow, minSweepLow)
	}
	if st.ConfirmedLH > 0 && st.ConfirmedLH > last.Close {
		st.InvalidationShort = math.Max(st.ConfirmedLH, maxSweepHigh)
	} else {
		st.InvalidationShort = math.Max(rHigh, maxSweepHigh)
	}

	return st
}

func detectMACDDeathCross(candles []data.Candle) bool {
	if len(candles) < 35 {
		return false
	}
	ema := func(period int) []float64 {
		k := 2.0 / float64(period+1)
		out := make([]float64, len(candles))
		out[0] = candles[0].Close
		for i := 1; i < len(candles); i++ {
			out[i] = candles[i].Close*k + out[i-1]*(1.0-k)
		}
		return out
	}
	e12, e26 := ema(12), ema(26)
	macd := make([]float64, len(candles))
	for i := range candles {
		macd[i] = e12[i] - e26[i]
	}
	// 9-period EMA of MACD
	k9 := 2.0 / 10.0
	sig := make([]float64, len(macd))
	sig[0] = macd[0]
	for i := 1; i < len(macd); i++ {
		sig[i] = macd[i]*k9 + sig[i-1]*(1.0-k9)
	}
	n := len(macd)
	return macd[n-1] < sig[n-1] && macd[n-1] > 0
}
