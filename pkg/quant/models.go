package quant

import (
	"math"
	"math/rand"
	"nofx-hl/pkg/data"
)

// Regime represents the 3-state HMM market regime.
type Regime string

const (
	RegimeTrend  Regime = "S1_TREND"
	RegimeChop   Regime = "S2_CHOP"
	RegimeCrisis Regime = "S3_CRISIS"
)

// OIQuadrant represents the Price x OI 4-quadrant derivatives map.
type OIQuadrant string

const (
	QuadQ1AccumBreakout   OIQuadrant = "Q1_ACCUM_BREAKOUT"
	QuadQ2SqueezeExhaust  OIQuadrant = "Q2_SQUEEZE_EXHAUST"
	QuadQ3KnifeCatchTrap  OIQuadrant = "Q3_KNIFE_CATCH_TRAP"
	QuadQ4LiqFlushBottom  OIQuadrant = "Q4_LIQ_FLUSH_BOTTOM"
	QuadNeutral           OIQuadrant = "NEUTRAL"
)

// QuantMetrics aggregates outputs of all 15 macro/statistical & microstructure models.
type QuantMetrics struct {
	// 5 Macro / Statistical Models
	KalmanOISlopeZ    float64 `json:"kalman_oi_slope_z"`
	KalmanPriceSlopeZ float64 `json:"kalman_price_slope_z"`
	ATR4H             float64 `json:"atr_4h"`
	ATR4HPct          float64 `json:"atr_4h_pct"`
	GARCH4HVolPct     float64 `json:"garch_4h_vol_pct"`
	HMMRegime         Regime  `json:"hmm_regime"`
	HMMTrendProb      float64 `json:"hmm_trend_prob"`
	BayesPostPTrend   float64 `json:"bayes_post_p_trend"`
	MCSLSurvivalP     float64 `json:"mc_sl_survival_p"`
	MCExpectedR       float64 `json:"mc_expected_r"`

	// 10 Microstructure / Execution Models
	OIQuadrant        OIQuadrant `json:"oi_quadrant"`
	HawkesBranchRatio float64    `json:"hawkes_branch_ratio"`
	HawkesDecayed     bool       `json:"hawkes_decayed"`
	KyleLambdaPct     float64    `json:"kyle_lambda_pct"` // Cross-sectional percentile (0-100; >=80 blacklisted)
	RollSpreadBps     float64    `json:"roll_spread_bps"`
	GlostenASBps      float64    `json:"glosten_as_bps"`
	OFIZScore         float64    `json:"ofi_z_score"`
	OFIEnabled        bool       `json:"ofi_enabled"` // Asset-gated: true on ETH/validated alts, false on BTC 1m
	MicropriceSkewBps float64    `json:"microprice_skew_bps"`
	QueueImbPUp       float64    `json:"queue_imb_p_up"`
	PoissonAnomaly    bool       `json:"poisson_anomaly"`
	ASQuoteSkewBps    float64    `json:"as_quote_skew_bps"`
	ExecSchedule      string     `json:"exec_schedule"` // "NATIVE_TWAP", "AC_BALANCED", "AC_URGENT", "POST_ONLY_MAKER"
}

// ComputeATR calculates standard Wilder ATR over n periods.
func ComputeATR(candles []data.Candle, period int) float64 {
	if len(candles) < 2 {
		return 0
	}
	if period <= 0 {
		period = 14
	}
	trs := make([]float64, 0, len(candles)-1)
	for i := 1; i < len(candles); i++ {
		h, l, pc := candles[i].High, candles[i].Low, candles[i-1].Close
		tr := math.Max(h-l, math.Max(math.Abs(h-pc), math.Abs(l-pc)))
		trs = append(trs, tr)
	}
	if len(trs) == 0 {
		return 0
	}
	if len(trs) < period {
		period = len(trs)
	}
	sum := 0.0
	for i := len(trs) - period; i < len(trs); i++ {
		sum += trs[i]
	}
	return sum / float64(period)
}

// AdaptiveKalmanSlopeZ runs a 1D volatility-coupled Kalman filter (R_t scales with recent variance)
// and returns the Z-score of the smoothed local slope.
func AdaptiveKalmanSlopeZ(series []float64) float64 {
	if len(series) < 6 {
		return 0
	}
	x := series[0]
	p := 1.0
	q := 0.05
	slopes := make([]float64, 0, len(series)-1)
	prevX := x
	for i := 1; i < len(series); i++ {
		diff := series[i] - series[i-1]
		// Volatility-coupled observation noise R_t suppresses spike-chasing during panics.
		r := 0.5 + 2.0*diff*diff/(math.Abs(series[i-1])*math.Abs(series[i-1])+1e-9)*1000.0
		pPred := p + q
		k := pPred / (pPred + r)
		x = x + k*(series[i]-x)
		p = (1.0 - k) * pPred
		if prevX != 0 {
			slopes = append(slopes, (x-prevX)/math.Abs(prevX))
		}
		prevX = x
	}
	return zScoreLast(slopes)
}

// AsymmetricGARCHVolPct fits a crypto-adapted GARCH(1,1) with inverted leverage effect
// (positive FOMO shocks amplify conditional volatility more strongly in crypto perps).
func AsymmetricGARCHVolPct(candles []data.Candle) float64 {
	if len(candles) < 10 {
		return 0
	}
	rets := make([]float64, 0, len(candles)-1)
	for i := 1; i < len(candles); i++ {
		if candles[i-1].Close > 0 {
			rets = append(rets, math.Log(candles[i].Close/candles[i-1].Close))
		}
	}
	if len(rets) < 5 {
		return 0
	}
	var varSum float64
	for _, r := range rets {
		varSum += r * r
	}
	uncondVar := varSum / float64(len(rets))
	omega := 0.05 * uncondVar
	alpha := 0.12
	gammaInverted := 0.06 // Inverted leverage: positive FOMO spikes expand variance
	beta := 0.80

	h := uncondVar
	for _, r := range rets {
		indPos := 0.0
		if r > 0 {
			indPos = 1.0
		}
		h = omega + (alpha+gammaInverted*indPos)*r*r + beta*h
	}
	return math.Sqrt(math.Max(h, 0)) * 100.0
}

// DetectHMMRegime classifies market state into S1_TREND, S2_CHOP, or S3_CRISIS using
// trend efficiency ratio + realized/GARCH volatility regime.
func DetectHMMRegime(candles []data.Candle, garchVolPct float64) (Regime, float64) {
	if len(candles) < 20 {
		return RegimeChop, 0.40
	}
	win := candles[len(candles)-20:]
	netMove := math.Abs(win[len(win)-1].Close - win[0].Close)
	pathLen := 0.0
	for i := 1; i < len(win); i++ {
		pathLen += math.Abs(win[i].Close - win[i-1].Close)
	}
	er := 0.0
	if pathLen > 0 {
		er = netMove / pathLen
	}
	// High volatility spike -> S3_CRISIS
	if garchVolPct >= 4.5 {
		return RegimeCrisis, 0.15
	}
	if er >= 0.35 && garchVolPct <= 3.5 {
		p := math.Min(0.92, 0.55+er*0.8)
		return RegimeTrend, round2(p)
	}
	return RegimeChop, round2(math.Max(0.20, 0.45*er))
}

// TemperedBayesPosterior combines correlated evidence in log-odds space with correlation damping kappa=0.55
// to prevent naive Bayes from outputting fake 95%-99% overconfidence.
func TemperedBayesPosterior(prior float64, logLikelihoodRatios []float64, kappa float64) float64 {
	if prior <= 0.01 {
		prior = 0.01
	}
	if prior >= 0.99 {
		prior = 0.99
	}
	if kappa <= 0 {
		kappa = 0.55
	}
	logOdds := math.Log(prior / (1.0 - prior))
	for _, llr := range logLikelihoodRatios {
		logOdds += kappa * llr
	}
	post := 1.0 / (1.0 + math.Exp(-logOdds))
	return round3(post)
}

// ClassifyOIQuadrant maps 4H-72H price delta, OI delta, funding rate, and wick structure to Q1-Q4.
func ClassifyOIQuadrant(priceChg72hPct, oiChg72hPct, fundingAnnualPct float64, hasLongLowerWick bool) OIQuadrant {
	switch {
	// Q4: Sharp flush + massive OI washout (>= 25% drop) + negative funding -> forced sellers cleared
	case priceChg72hPct <= -5.0 && oiChg72hPct <= -25.0 && fundingAnnualPct < 0:
		return QuadQ4LiqFlushBottom
	// Q3: Breakdown + local OI rising (or refusing to clear) + positive funding -> knife-catchers trapped -> CRASH_OI_LOCK
	case priceChg72hPct <= -4.0 && oiChg72hPct > 1.5 && fundingAnnualPct > 0:
		return QuadQ3KnifeCatchTrap
	// Q2: Parabolic rally + OI dropping sharply + elevated funding -> short squeeze exhaustion
	case priceChg72hPct >= 8.0 && oiChg72hPct <= -8.0 && fundingAnnualPct >= 25.0:
		return QuadQ2SqueezeExhaust
	// Q1: Quiet base / breakout + surging OI + neutral/healthy funding
	case priceChg72hPct >= -1.5 && oiChg72hPct >= 6.0 && fundingAnnualPct >= -10.0 && fundingAnnualPct <= 35.0:
		return QuadQ1AccumBreakout
	case hasLongLowerWick && oiChg72hPct <= -25.0 && fundingAnnualPct < 0:
		return QuadQ4LiqFlushBottom
	default:
		return QuadNeutral
	}
}

// ComputeRollSpreadBps estimates effective bid-ask spread via Roll's serial covariance model,
// falling back to live L2 spread when momentum makes cov > 0.
func ComputeRollSpreadBps(candles []data.Candle, liveL2SpreadBps float64) float64 {
	if len(candles) < 12 {
		return liveL2SpreadBps
	}
	diffs := make([]float64, 0, len(candles)-1)
	for i := 1; i < len(candles); i++ {
		diffs = append(diffs, candles[i].Close-candles[i-1].Close)
	}
	var mean float64
	for _, d := range diffs {
		mean += d
	}
	mean /= float64(len(diffs))
	var cov float64
	for i := 1; i < len(diffs); i++ {
		cov += (diffs[i] - mean) * (diffs[i-1] - mean)
	}
	cov /= float64(len(diffs) - 1)
	lastPx := candles[len(candles)-1].Close
	if cov >= 0 || lastPx <= 0 {
		return round2(liveL2SpreadBps)
	}
	rollSpread := 2.0 * math.Sqrt(-cov)
	rollBps := (rollSpread / lastPx) * 10000.0
	if liveL2SpreadBps > 0 {
		return round2(math.Max(liveL2SpreadBps, math.Min(rollBps, liveL2SpreadBps*4.0)))
	}
	return round2(rollBps)
}

// FundingAwareASQuoteSkewBps computes the 2026 Hyperliquid funding-aware Avellaneda-Stoikov
// reservation price skew in bps: positive funding tightens asks / widens bids to reduce long inventory.
func FundingAwareASQuoteSkewBps(inventoryNorm, vol4HPct, fundingHourly float64) float64 {
	gamma := 0.15
	tau := 1.0
	sigma := vol4HPct / 100.0
	// Reservation skew = -q * gamma * sigma^2 * tau - funding_carry_adjustment
	invSkew := -inventoryNorm * gamma * sigma * sigma * tau * 10000.0
	fundingSkew := -fundingHourly * 10000.0 * 4.0 // 4h horizon carry skew
	return round2(invSkew + fundingSkew)
}

// ChooseExecutionSchedule selects Native Sunlit TWAP vs Almgren-Chriss vs Post-Only Maker.
func ChooseExecutionSchedule(track string, urgentBreakout bool, notionalUSD float64) string {
	if track == "TRACK_B" {
		return "POST_ONLY_MAKER"
	}
	if urgentBreakout {
		return "AC_URGENT"
	}
	if notionalUSD >= 25000 {
		return "NATIVE_TWAP"
	}
	return "AC_BALANCED"
}

// FastMonteCarloPreCheck runs nPaths heavy-tail (Student-t df=4) paths with wick-sweep injection
// to verify stop-loss survival probability and expected R before approving a trade.
func FastMonteCarloPreCheck(entry, stopLoss, target, atr, bufferMult float64, isLong bool, nPaths int, seed int64) (survivalP, expectedR float64) {
	if nPaths <= 0 {
		nPaths = 1000
	}
	riskDist := math.Abs(entry - stopLoss)
	if riskDist <= 0 || atr <= 0 {
		return 0, 0
	}
	rng := rand.New(rand.NewSource(seed))
	survived := 0
	totalR := 0.0
	costR := (entry * 0.0010) / riskDist // 10 bps round-trip friction in R

	for i := 0; i < nPaths; i++ {
		// Path regime: 42% false breakout, 43% normal swing, 15% blue-sky fat tail
		u := rng.Float64()
		drift := 0.0
		maxSteps := 36
		if u < 0.42 {
			drift = -0.14 * atr
		} else if u < 0.85 {
			drift = 0.24 * atr
		} else {
			drift = 0.48 * atr
		}

		px := entry
		dir := 1.0
		if !isLong {
			dir = -1.0
		}
		wickInjected := (u >= 0.42 && rng.Float64() < 0.50)
		wickBar := 1 + rng.Intn(6)
		wickDepth := (0.10 + rng.Float64()*0.58) * atr

		hitEarlyWick := false
		stopped := false
		partialTaken := false
		breakevenArmed := false
		currStop := stopLoss
		peakFav := 0.0
		realizedR := 0.0
		remSize := 1.0

		for step := 1; step <= maxSteps; step++ {
			// Student-t(df=4) innovation via normal / sqrt(chi2(4)/4)
			z := rng.NormFloat64()
			chi2 := 0.0
			for k := 0; k < 4; k++ {
				g := rng.NormFloat64()
				chi2 += g * g
			}
			tShock := z / math.Sqrt(chi2/4.0)
			if tShock > 6 {
				tShock = 6
			} else if tShock < -6 {
				tShock = -6
			}

			stepMove := dir*drift + 0.55*atr*tShock
			nextPx := px + stepMove

			lowExcursion := nextPx
			if isLong {
				lowExcursion = math.Min(px, nextPx)
				if wickInjected && step == wickBar {
					// Routine liquidity sweep below structural invalidation
					inv := stopLoss + bufferMult*atr
					lowExcursion = math.Min(lowExcursion, inv-wickDepth)
				}
				if lowExcursion <= currStop {
					if step <= 6 {
						hitEarlyWick = true
					}
					realizedR += remSize * ((currStop - entry) / riskDist)
					stopped = true
					break
				}
				favR := (nextPx - entry) / riskDist
				if favR > peakFav {
					peakFav = favR
				}
				// +2R 30% partial TP + move to breakeven
				if !partialTaken && favR >= 2.0 {
					realizedR += 0.30 * 2.0
					remSize = 0.70
					partialTaken = true
					breakevenArmed = true
					currStop = math.Max(currStop, entry+entry*0.0005)
				}
				// Non-repainting HL trailing proxy after breakeven
				if breakevenArmed && favR >= 2.8 {
					trailStop := nextPx - 1.35*atr
					if trailStop > currStop {
						currStop = trailStop
					}
				}
			} else {
				highExcursion := math.Max(px, nextPx)
				if wickInjected && step == wickBar {
					inv := stopLoss - bufferMult*atr
					highExcursion = math.Max(highExcursion, inv+wickDepth)
				}
				if highExcursion >= currStop {
					if step <= 6 {
						hitEarlyWick = true
					}
					realizedR += remSize * ((entry - currStop) / riskDist)
					stopped = true
					break
				}
				favR := (entry - nextPx) / riskDist
				if !partialTaken && favR >= 2.0 {
					realizedR += 0.30 * 2.0
					remSize = 0.70
					partialTaken = true
					breakevenArmed = true
					currStop = math.Min(currStop, entry-entry*0.0005)
				}
				if breakevenArmed && favR >= 2.8 {
					trailStop := nextPx + 1.35*atr
					if trailStop < currStop {
						currStop = trailStop
					}
				}
			}
			px = nextPx
		}
		if !stopped {
			if isLong {
				realizedR += remSize * ((px - entry) / riskDist)
			} else {
				realizedR += remSize * ((entry - px) / riskDist)
			}
		}
		if !hitEarlyWick {
			survived++
		}
		totalR += (realizedR - costR)
	}
	return round3(float64(survived) / float64(nPaths)), round3(totalR / float64(nPaths))
}

func zScoreLast(vals []float64) float64 {
	if len(vals) < 3 {
		return 0
	}
	var sum float64
	for _, v := range vals {
		sum += v
	}
	mean := sum / float64(len(vals))
	var sq float64
	for _, v := range vals {
		d := v - mean
		sq += d * d
	}
	std := math.Sqrt(sq / float64(len(vals)))
	if std == 0 {
		return 0
	}
	return round2((vals[len(vals)-1] - mean) / std)
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }
func round3(v float64) float64 { return math.Round(v*1000) / 1000 }
