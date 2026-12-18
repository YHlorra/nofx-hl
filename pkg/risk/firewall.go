package risk

import (
	"fmt"
	"math"
	"math/big"
	"nofx-hl/pkg/data"
	"nofx-hl/pkg/quant"
	"sync"
	"time"
)

// Track identifies physically isolated strategy pools.
type Track string

const (
	TrackA Track = "TRACK_A" // 80% pool: HTF trend swing
	TrackB Track = "TRACK_B" // 20% pool: pullback scalp + Q4 short-term long whitelist
)

// FirewallConfig stores hard-coded limits that the LLM can NEVER modify.
type FirewallConfig struct {
	TrackARiskPct          float64 // 0.010 (1.0% equity)
	TrackAPlusRiskPct      float64 // 0.015 (1.5% for A+ progressive exposure)
	TrackBRiskPct          float64 // 0.0025 (0.25% equity)
	TrackAMaxLeverage      float64 // 3.0x default (5.0x absolute ceiling)
	TrackBMaxLeverage      float64 // 3.0x
	DefaultATRBufferMult   float64 // 0.75x (within 0.5x-1.0x sweet spot)
	TrackBScalpATRMult     float64 // 0.35x 15m ATR (normal scalp)
	TrackBQ4ATRMult        float64 // 0.75x (expanded volatility buffer for Q4 flush long)
	RoundTripFeeBps        float64 // 3.0 bps Maker (Hyperliquid 1.5 bps/side) or 9.0 bps Taker
	BaseStopSlippageBps    float64 // 8.0 bps expected stop market slippage
	MaxFeePctOfRisk        float64 // 15.0%
	MinNetRRTrackA         float64 // 3.0R for vacuum swing (2.0R absolute floor)
	MinNetRRTrackB         float64 // 1.2R
	TrackBMaxDailyLosses   int     // 3 consecutive losses -> lock until UTC 00:00
	TrackBMaxDailyDDPct    float64 // -0.75% -> lock until UTC 00:00
	DrawdownHalfPct        float64 // -5.0% -> 0.5x size
	DrawdownQuarterPct     float64 // -8.0% -> 0.25x size
	DrawdownGlobalHaltPct  float64 // -15.0% -> global physical halt
}

func DefaultFirewallConfig() FirewallConfig {
	return FirewallConfig{
		TrackARiskPct:         0.010,
		TrackAPlusRiskPct:     0.015,
		TrackBRiskPct:         0.0025,
		TrackAMaxLeverage:     3.0,
		TrackBMaxLeverage:     3.0,
		DefaultATRBufferMult:  0.75,
		TrackBScalpATRMult:    0.35,
		TrackBQ4ATRMult:       0.75,
		RoundTripFeeBps:       7.0, // Hyperliquid Maker/Taker blend
		BaseStopSlippageBps:   8.0,
		MaxFeePctOfRisk:       15.0,
		MinNetRRTrackA:        2.0,
		MinNetRRTrackB:        1.2,
		TrackBMaxDailyLosses:  3,
		TrackBMaxDailyDDPct:   0.75,
		DrawdownHalfPct:       5.0,
		DrawdownQuarterPct:    8.0,
		DrawdownGlobalHaltPct: 15.0,
	}
}

// SizingRequest is passed from the deterministic engine to the physical firewall.
type SizingRequest struct {
	Track              Track
	Coin               string
	Side               string // "LONG" or "SHORT"
	Tier               string // "A+", "A", "B"
	IsQ4Whitelist      bool
	EntryPrice         float64
	InvalidationPrice  float64
	TargetPrice        float64
	ATR                float64
	GARCHVolPrice      float64
	LiqBelow           []data.LiqMagnet
	LiqAbove           []data.LiqMagnet
	PoolEquityUSD      float64
	AccountPeakEquity  float64
	CurrentTotalEquity float64
	RedTeamSizeScale   float64 // 1.0 normal, 0.5 warning, 0.0 veto
}

// SizingResult is the exact decimal-calculated, firewall-approved order envelope.
type SizingResult struct {
	Approved          bool    `json:"approved"`
	RejectReason      string  `json:"reject_reason,omitempty"`
	Track             Track   `json:"track"`
	Side              string  `json:"side"`
	EntryPrice        float64 `json:"entry_price"`
	InvalidationPrice float64 `json:"invalidation_price"`
	StopLossPrice     float64 `json:"stop_loss_price"`
	ATRBufferUsed     float64 `json:"atr_buffer_used"`
	MagnetAvoided     bool    `json:"magnet_avoided"`
	TargetPrice       float64 `json:"target_price"`
	QuantityCoins     string  `json:"quantity_coins"` // Exact decimal string via math/big.Rat
	QuantityFloat     float64 `json:"quantity_float"`
	NotionalUSD       float64 `json:"notional_usd"`
	MaxRiskUSD        float64 `json:"max_risk_usd"`
	ImpliedLeverage   float64 `json:"implied_leverage"`
	SlippageMultUsed  float64 `json:"slippage_mult_used"`
	NetRR             float64 `json:"net_rr"`
	FeePctOfRisk      float64 `json:"fee_pct_of_risk"`
	DrawdownScale     float64 `json:"drawdown_scale"`
}

// FastPathEvent represents an exchange/microstructure emergency that bypasses the LLM completely.
type FastPathEvent struct {
	TriggerType string // "HAWKES_SPIKE", "L2_DEPTH_EVAPORATION", "CRASH_OI_LOCK", "ADL_RECEIPT", "GLOBAL_DRAWDOWN_HALT"
	Coin        string
	Action      string // "CANCEL_PASSIVE_QUOTES", "LOCK_LONGS", "REDUCE_50PCT", "GLOBAL_HALT"
	Detail      string
	Timestamp   time.Time
}

// Firewall enforces all hard risk boundaries outside the LLM.
type Firewall struct {
	mu                  sync.Mutex
	cfg                 FirewallConfig
	trackBConsecLosses  int
	trackBDailyLossPct  float64
	trackBLockedUntil   time.Time
	globalHalted        bool
	globalHaltReason    string
	recentSlippageBps   []float64 // Last 5 fills for fast-regime slippage expansion
	slippageP75Baseline float64
}

func NewFirewall(cfg FirewallConfig) *Firewall {
	return &Firewall{
		cfg:                 cfg,
		slippageP75Baseline: cfg.BaseStopSlippageBps,
	}
}

// RecordSlippage updates the 5-fill rolling slippage tracker; if >=3 of last 5 fills breach P75,
// the firewall automatically multiplies stop-slippage buffer by 2.5x to shrink position size.
func (f *Firewall) RecordSlippage(slippageBps float64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.recentSlippageBps = append(f.recentSlippageBps, slippageBps)
	if len(f.recentSlippageBps) > 5 {
		f.recentSlippageBps = f.recentSlippageBps[len(f.recentSlippageBps)-5:]
	}
}

func (f *Firewall) slippageMultiplierLocked() float64 {
	breaches := 0
	for _, s := range f.recentSlippageBps {
		if s > f.slippageP75Baseline {
			breaches++
		}
	}
	if breaches >= 3 {
		return 2.5 // Fast-regime slippage expansion
	}
	return 1.0
}

// RecordTrackBResult updates Track B's daily loss counter and enforces the physical lock until UTC 00:00.
func (f *Firewall) RecordTrackBResult(pnlPctOfTotalEquity float64, now time.Time) (locked bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	nowUTC := now.UTC()
	if nowUTC.After(f.trackBLockedUntil) && !f.trackBLockedUntil.IsZero() {
		// New UTC day reset
		f.trackBConsecLosses = 0
		f.trackBDailyLossPct = 0
		f.trackBLockedUntil = time.Time{}
	}
	if pnlPctOfTotalEquity < 0 {
		f.trackBConsecLosses++
		f.trackBDailyLossPct += math.Abs(pnlPctOfTotalEquity)
	} else if pnlPctOfTotalEquity > 0 {
		f.trackBConsecLosses = 0
	}
	if f.trackBConsecLosses >= f.cfg.TrackBMaxDailyLosses || f.trackBDailyLossPct >= f.cfg.TrackBMaxDailyDDPct {
		nextUTC := time.Date(nowUTC.Year(), nowUTC.Month(), nowUTC.Day()+1, 0, 0, 0, 0, time.UTC)
		f.trackBLockedUntil = nextUTC
		return true
	}
	return false
}

// IsTrackBLocked reports whether Track B is physically locked until next UTC 00:00.
func (f *Firewall) IsTrackBLocked(now time.Time) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.trackBLockedUntil.IsZero() {
		return false
	}
	return now.UTC().Before(f.trackBLockedUntil)
}

// CheckFastPathInterrupt evaluates emergency microstructure or account signals without waiting for LLM.
func (f *Firewall) CheckFastPathInterrupt(coin string, hawkesRatio float64, l2DepthDropPct float64, crashOILock bool, adlTriggered bool, accountDDPct float64, now time.Time) []FastPathEvent {
	f.mu.Lock()
	defer f.mu.Unlock()
	var events []FastPathEvent
	if accountDDPct >= f.cfg.DrawdownGlobalHaltPct {
		f.globalHalted = true
		f.globalHaltReason = fmt.Sprintf("Account drawdown %.2f%% reached -%.1f%% hard halt", accountDDPct, f.cfg.DrawdownGlobalHaltPct)
		events = append(events, FastPathEvent{
			TriggerType: "GLOBAL_DRAWDOWN_HALT",
			Coin:        "ALL",
			Action:      "GLOBAL_HALT",
			Detail:      f.globalHaltReason,
			Timestamp:   now,
		})
	}
	if crashOILock {
		events = append(events, FastPathEvent{
			TriggerType: "CRASH_OI_LOCK",
			Coin:        coin,
			Action:      "LOCK_LONGS",
			Detail:      "Q3 breakdown with rising OI & positive funding; all long entries physically blocked",
			Timestamp:   now,
		})
	}
	if hawkesRatio >= 0.45 || l2DepthDropPct >= 50.0 {
		events = append(events, FastPathEvent{
			TriggerType: "L2_DEPTH_EVAPORATION",
			Coin:        coin,
			Action:      "CANCEL_PASSIVE_QUOTES",
			Detail:      fmt.Sprintf("Hawkes=%.3f DepthDrop=%.1f%% -> cancel Track B passive quotes immediately", hawkesRatio, l2DepthDropPct),
			Timestamp:   now,
		})
	}
	if adlTriggered {
		events = append(events, FastPathEvent{
			TriggerType: "ADL_RECEIPT",
			Coin:        coin,
			Action:      "RECONCILE_NET_EXPOSURE",
			Detail:      "Exchange ADL event detected -> reconcile exchange snapshot and freeze new entries",
			Timestamp:   now,
		})
	}
	return events
}

// ComputeAndApproveSizing enforces all 5 Effective Stop-Loss Standards, liquidation magnet avoidance,
// slippage-adjusted fixed fractional sizing (via exact big.Rat), low-leverage cap, and drawdown ladder.
func (f *Firewall) ComputeAndApproveSizing(req SizingRequest, now time.Time) SizingResult {
	f.mu.Lock()
	defer f.mu.Unlock()

	res := SizingResult{
		Track:             req.Track,
		Side:              req.Side,
		EntryPrice:        req.EntryPrice,
		InvalidationPrice: req.InvalidationPrice,
		TargetPrice:       req.TargetPrice,
	}

	if f.globalHalted {
		res.RejectReason = "GLOBAL_HALT_ACTIVE: " + f.globalHaltReason
		return res
	}
	if req.RedTeamSizeScale <= 0 {
		res.RejectReason = "BLIND_RED_TEAM_VETO"
		return res
	}
	if req.Track == TrackB && !f.trackBLockedUntil.IsZero() && now.UTC().Before(f.trackBLockedUntil) {
		res.RejectReason = fmt.Sprintf("TRACK_B_DAILY_LOCKED_UNTIL_%s", f.trackBLockedUntil.Format(time.RFC3339))
		return res
	}
	if req.EntryPrice <= 0 || req.InvalidationPrice <= 0 || req.PoolEquityUSD <= 0 {
		res.RejectReason = "INVALID_PRICE_OR_EQUITY"
		return res
	}

	// Account drawdown ladder (-5% -> 0.5x, -8% -> 0.25x, -15% -> halt)
	ddPct := 0.0
	if req.AccountPeakEquity > 0 && req.CurrentTotalEquity < req.AccountPeakEquity {
		ddPct = ((req.AccountPeakEquity - req.CurrentTotalEquity) / req.AccountPeakEquity) * 100.0
	}
	if ddPct >= f.cfg.DrawdownGlobalHaltPct {
		f.globalHalted = true
		f.globalHaltReason = fmt.Sprintf("drawdown %.2f%% >= %.1f%%", ddPct, f.cfg.DrawdownGlobalHaltPct)
		res.RejectReason = "GLOBAL_DRAWDOWN_15PCT_HALT"
		return res
	}
	ddScale := 1.0
	if ddPct >= f.cfg.DrawdownQuarterPct {
		ddScale = 0.25
	} else if ddPct >= f.cfg.DrawdownHalfPct {
		ddScale = 0.50
	}
	res.DrawdownScale = ddScale

	// Standard 2: Volatility Buffer = max(ATR, GARCH_vol) * bufferMult
	volUnit := math.Max(req.ATR, req.GARCHVolPrice)
	bufMult := f.cfg.DefaultATRBufferMult
	if req.Track == TrackB {
		if req.IsQ4Whitelist {
			bufMult = f.cfg.TrackBQ4ATRMult // Expanded anti-sweep buffer for post-flush Q4 longs
		} else {
			bufMult = f.cfg.TrackBScalpATRMult
		}
	}
	res.ATRBufferUsed = bufMult

	var stopPx float64
	if req.Side == "LONG" {
		stopPx = req.InvalidationPrice - bufMult*volUnit
		// Check Liquidation Heatmap Magnet avoidance: never place SL right inside a bright yellow long-liq wall
		for _, m := range req.LiqBelow {
			if m.RelativeIntensity >= 0.65 && stopPx >= m.Price*0.996 && stopPx <= m.Price*1.008 {
				stopPx = m.Price * 0.995
				res.MagnetAvoided = true
			}
		}
		if stopPx >= req.EntryPrice || stopPx <= 0 {
			res.RejectReason = "INVALID_LONG_STOP_ABOVE_ENTRY"
			return res
		}
	} else {
		stopPx = req.InvalidationPrice + bufMult*volUnit
		for _, m := range req.LiqAbove {
			if m.RelativeIntensity >= 0.65 && stopPx <= m.Price*1.004 && stopPx >= m.Price*0.992 {
				stopPx = m.Price * 1.005
				res.MagnetAvoided = true
			}
		}
		if stopPx <= req.EntryPrice {
			res.RejectReason = "INVALID_SHORT_STOP_BELOW_ENTRY"
			return res
		}
	}
	res.StopLossPrice = stopPx

	// Standard 3: Slippage-Adjusted Fixed Fractional Sizing using exact math/big.Rat
	riskPct := f.cfg.TrackARiskPct
	maxLev := f.cfg.TrackAMaxLeverage
	minRR := f.cfg.MinNetRRTrackA
	if req.Track == TrackA && req.Tier == "A+" {
		riskPct = f.cfg.TrackAPlusRiskPct
	} else if req.Track == TrackB {
		riskPct = f.cfg.TrackBRiskPct
		maxLev = f.cfg.TrackBMaxLeverage
		minRR = f.cfg.MinNetRRTrackB
	}

	slipMult := f.slippageMultiplierLocked()
	res.SlippageMultUsed = slipMult

	rawStopDist := math.Abs(req.EntryPrice - stopPx)
	slipPerCoin := req.EntryPrice * (f.cfg.BaseStopSlippageBps / 10000.0) * slipMult
	feePerCoin := req.EntryPrice * (f.cfg.RoundTripFeeBps / 10000.0)
	effectiveLossPerCoin := rawStopDist + slipPerCoin + feePerCoin

	// Exact rational calculation for maxRiskUSD and quantity
	equityRat := new(big.Rat).SetFloat64(req.PoolEquityUSD)
	riskPctRat := new(big.Rat).SetFloat64(riskPct * ddScale * req.RedTeamSizeScale)
	maxRiskRat := new(big.Rat).Mul(equityRat, riskPctRat)
	lossCoinRat := new(big.Rat).SetFloat64(effectiveLossPerCoin)
	qtyRat := new(big.Rat).Quo(maxRiskRat, lossCoinRat)

	qtyFloat, _ := qtyRat.Float64()
	maxRiskFloat, _ := maxRiskRat.Float64()
	notional := qtyFloat * req.EntryPrice
	impliedLev := notional / req.PoolEquityUSD

	// Standard 4: Hard low-leverage & Anti-ADL cap (Track A <= 3x)
	if impliedLev > maxLev {
		notional = req.PoolEquityUSD * maxLev
		qtyFloat = notional / req.EntryPrice
		qtyRat = new(big.Rat).SetFloat64(qtyFloat)
		impliedLev = maxLev
	}

	// Economic feasibility gates: round-trip fee <= 15% of risk AND net R:R >= minRR
	feePctOfRisk := (feePerCoin / effectiveLossPerCoin) * 100.0
	if feePctOfRisk > f.cfg.MaxFeePctOfRisk {
		res.FeePctOfRisk = math.Round(feePctOfRisk*100) / 100
		res.RejectReason = fmt.Sprintf("FEE_DRAG_%.1fPCT_EXCEEDS_15PCT_CAP", feePctOfRisk)
		return res
	}

	rawReward := math.Abs(req.TargetPrice - req.EntryPrice)
	netReward := rawReward - feePerCoin
	netRR := netReward / effectiveLossPerCoin
	if netRR < minRR {
		res.NetRR = math.Round(netRR*100) / 100
		res.RejectReason = fmt.Sprintf("NET_RR_%.2f_BELOW_MIN_%.1f", netRR, minRR)
		return res
	}

	// Standard 4b: Ensure stop-to-liquidation cushion >= 3x stop distance (approx liq dist = 1/lev)
	stopDistPct := rawStopDist / req.EntryPrice
	if impliedLev > 0 && (1.0/impliedLev) < 3.0*stopDistPct {
		res.RejectReason = "ANTI_ADL_LIQUIDATION_CUSHION_TOO_THIN"
		return res
	}

	res.Approved = true
	res.QuantityCoins = qtyRat.FloatString(6)
	res.QuantityFloat = qtyFloat
	res.NotionalUSD = math.Round(notional*100) / 100
	res.MaxRiskUSD = math.Round(maxRiskFloat*100) / 100
	res.ImpliedLeverage = math.Round(impliedLev*100) / 100
	res.NetRR = math.Round(netRR*100) / 100
	res.FeePctOfRisk = math.Round(feePctOfRisk*100) / 100
	return res
}

// TrailingStopManager implements Track A's 3-step non-repainting HL trailing stop:
// 1) NEVER move to breakeven early.
// 2) At +2.0R take 30% partial TP and move stop to breakeven + fees.
// 3) Step-trail remaining 70% to ConfirmedHL - 0.5x ATR (never widen stop downward!).
type TrailingStopManager struct {
	IsLong         bool
	EntryPrice     float64
	InitialRisk    float64
	CurrentStop    float64
	PartialTPTaken bool
	BreakevenArmed bool
	HLState        *quant.NonRepaintingHLState
}

func NewTrailingStopManager(isLong bool, entry, initialStop float64) *TrailingStopManager {
	return &TrailingStopManager{
		IsLong:      isLong,
		EntryPrice:  entry,
		InitialRisk: math.Abs(entry - initialStop),
		CurrentStop: initialStop,
		HLState:     &quant.NonRepaintingHLState{IsLong: isLong},
	}
}

// OnCandleClose evaluates one closed 4H/D1 bar and returns (take30PctTP, newStopPrice, stopHit).
func (m *TrailingStopManager) OnCandleClose(c data.Candle, atr float64) (takePartial30 bool, updatedStop float64, stoppedOut bool) {
	if m.IsLong {
		if c.Low <= m.CurrentStop {
			return false, m.CurrentStop, true
		}
		favR := (c.High - m.EntryPrice) / m.InitialRisk
		closeR := (c.Close - m.EntryPrice) / m.InitialRisk
		if !m.PartialTPTaken && favR >= 2.0 {
			m.PartialTPTaken = true
			m.BreakevenArmed = true
			be := m.EntryPrice * 1.0008 // entry + round-trip fees
			if be > m.CurrentStop {
				m.CurrentStop = be
			}
			takePartial30 = true
		} else if !m.BreakevenArmed && closeR >= 1.8 {
			m.BreakevenArmed = true
			be := m.EntryPrice * 1.0008
			if be > m.CurrentStop {
				m.CurrentStop = be
			}
		}
		if m.HLState.Step(c, atr) && m.BreakevenArmed {
			candidate := m.HLState.ConfirmedHL - 0.5*atr
			if candidate > m.CurrentStop { // Strictly monotonic tightening
				m.CurrentStop = candidate
			}
		}
	} else {
		if c.High >= m.CurrentStop {
			return false, m.CurrentStop, true
		}
		favR := (m.EntryPrice - c.Low) / m.InitialRisk
		closeR := (m.EntryPrice - c.Close) / m.InitialRisk
		if !m.PartialTPTaken && favR >= 2.0 {
			m.PartialTPTaken = true
			m.BreakevenArmed = true
			be := m.EntryPrice * 0.9992
			if be < m.CurrentStop {
				m.CurrentStop = be
			}
			takePartial30 = true
		} else if !m.BreakevenArmed && closeR >= 1.8 {
			m.BreakevenArmed = true
			be := m.EntryPrice * 0.9992
			if be < m.CurrentStop {
				m.CurrentStop = be
			}
		}
		if m.HLState.Step(c, atr) && m.BreakevenArmed {
			candidate := m.HLState.ConfirmedLH + 0.5*atr
			if candidate < m.CurrentStop {
				m.CurrentStop = candidate
			}
		}
	}
	return takePartial30, m.CurrentStop, false
}
