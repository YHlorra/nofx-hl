package quant

import (
	"encoding/json"
	"math"
	"nofx-hl/pkg/data"
)

// GateConfig defines hard deterministic thresholds that filter ~88% of noise before LLM calls.
type GateConfig struct {
	MinDayVolUSD          float64 // Default: $50,000,000 (rejects thin illiquid coins)
	MinDepthToNotional    float64 // Default: 25x (Top-20 L2 depth >= 25x target notional)
	MaxKyleLambdaPct      float64 // Default: 80.0 (top 20% price impact blacklisted)
	MaxSpreadBps          float64 // Default: 15.0 bps
	MinBayesPosterior     float64 // Default: 0.70 for Track A
	MinMCSLSurvivalP      float64 // Default: 0.80
	MinNetRRTrackA        float64 // Default: 3.0R for vacuum swing (2.0R min overall)
	MinNetRRTrackB        float64 // Default: 1.5R for scalp
	Q4MinOIDropPct        float64 // Default: -25.0%
	Q4MinHawkesDecayMins  int     // Default: 30 minutes
}

func DefaultGateConfig() GateConfig {
	return GateConfig{
		MinDayVolUSD:         50_000_000,
		MinDepthToNotional:   25.0,
		MaxKyleLambdaPct:     80.0,
		MaxSpreadBps:         15.0,
		MinBayesPosterior:    0.70,
		MinMCSLSurvivalP:     0.80,
		MinNetRRTrackA:       3.0,
		MinNetRRTrackB:       1.5,
		Q4MinOIDropPct:       -25.0,
		Q4MinHawkesDecayMins: 30,
	}
}

// GateDecision is the deterministic pass/sleep result before invoking any LLM.
type GateDecision struct {
	Pass                   bool     `json:"pass"`
	Track                  string   `json:"track"` // "TRACK_A" or "TRACK_B"
	ProposedSide           string   `json:"proposed_side"` // "LONG", "SHORT", "NONE"
	CrashOILock            bool     `json:"crash_oi_lock"`
	TrackBQ4LongWhitelist  bool     `json:"track_b_q4_rebound_whitelist"`
	MacroBlackout          bool     `json:"macro_blackout"`
	ThinCoinBlacklisted    bool     `json:"thin_coin_blacklisted"`
	RejectReasons          []string `json:"reject_reasons,omitempty"`
}

// RiskEnvelopePreview is computed deterministically outside the LLM (read-only for Agents).
type RiskEnvelopePreview struct {
	InvalidationPrice float64 `json:"invalidation_price"`
	ATRBufferMult     float64 `json:"atr_buffer_mult"`
	StopLossPrice     float64 `json:"stop_loss_price"`
	StopDistancePct   float64 `json:"stop_distance_pct"`
	TargetPrice       float64 `json:"target_price"`
	MaxRiskUSD        float64 `json:"max_risk_usd"`
	MaxNotionalUSD    float64 `json:"max_notional_usd"`
	ImpliedLeverage   float64 `json:"implied_leverage"`
	NetRR             float64 `json:"net_rr"`
	FeePctOfRisk      float64 `json:"fee_pct_of_risk"`
	EconomicCheckPass bool    `json:"economic_check_pass"`
}

// StateVector is the ~565-token compact JSON contract sent to Main Strategy Agent
// (and stripped of sentiment/framing for Blind Red-Team Agent).
type StateVector struct {
	Meta struct {
		Coin       string  `json:"coin"`
		Exchange   string  `json:"exchange"`
		Price      float64 `json:"price"`
		Track      string  `json:"track"`
		Side       string  `json:"proposed_side"`
		HMMRegime  Regime  `json:"hmm_regime"`
		KylePct    float64 `json:"kyle_lambda_pct"`
		SpreadBps  float64 `json:"roll_spread_bps"`
		CrashLock  bool    `json:"crash_oi_lock"`
		Q4Whitelist bool   `json:"track_b_q4_rebound_whitelist"`
	} `json:"meta"`
	HTF          HTFStructure        `json:"htf_structure"`
	PerpHoleCard struct {
		Quadrant         OIQuadrant       `json:"oi_quadrant"`
		OIChg72hPct      float64          `json:"oi_chg_72h_pct"`
		OIKalmanResidZ   float64          `json:"oi_kalman_resid_z"`
		FundingAnnualPct float64          `json:"funding_annual_pct"`
		FundingZ30       float64          `json:"funding_z30"`
		LiqBelow         []data.LiqMagnet `json:"liq_below,omitempty"`
		LiqAbove         []data.LiqMagnet `json:"liq_above,omitempty"`
	} `json:"perp_hole_cards"`
	Quant QuantMetrics        `json:"quant_models"`
	Risk  RiskEnvelopePreview `json:"deterministic_risk_envelope"`
	Macro struct {
		HoursToHighImpactEvent float64               `json:"hours_to_high_impact_event"`
		VerifiedNewsSummary    string                `json:"verified_news_summary"`
		Breadth                data.BreadthSnapshot  `json:"breadth"`
	} `json:"macro_context"`
}

// NeutralRedTeamPayload strips directional framing and catalyst prose from the Main Agent
// so the Blind Red-Team Agent evaluates strictly objective numbers and adversarial falsification.
type NeutralRedTeamPayload struct {
	Coin             string              `json:"coin"`
	Price            float64             `json:"price"`
	Track            string              `json:"track"`
	ProposedSide     string              `json:"proposed_side"`
	ProposedEntry    float64             `json:"proposed_entry"`
	InvalidationPx   float64             `json:"invalidation_price"`
	StopLossPx       float64             `json:"stop_loss_price"`
	OIQuadrant       OIQuadrant          `json:"oi_quadrant"`
	OIChg72hPct      float64             `json:"oi_chg_72h_pct"`
	FundingAnnualPct float64             `json:"funding_annual_pct"`
	SpreadBps        float64             `json:"spread_bps"`
	KylePct          float64             `json:"kyle_lambda_pct"`
	HMMRegime        Regime              `json:"hmm_regime"`
	Above20WSMA      bool                `json:"above_20w_sma"`
	BreadthTier      data.BreadthTier    `json:"breadth_extreme_tier"`
	LiqBelow         []data.LiqMagnet    `json:"liq_below,omitempty"`
	LiqAbove         []data.LiqMagnet    `json:"liq_above,omitempty"`
	RiskEnvelope     RiskEnvelopePreview `json:"deterministic_risk_envelope"`
}

// GateInput bundles all quantitative inputs for deterministic pre-filtering.
type GateInput struct {
	Asset                  data.AssetContext
	L2                     *data.L2Snapshot
	HTF                    HTFStructure
	Quant                  QuantMetrics
	Breadth                data.BreadthSnapshot
	OIChg72hPct            float64
	TargetNotionalUSD      float64
	HoursToMacroEvent      float64 // < 2.0 triggers macro blackout
	MinutesSinceFlushPeak  int     // For Track B Q4 decay check (>= 30m)
	SpreadNormalized       bool
	ReclaimedWickMidpoint  bool
	Track                  string // "TRACK_A" or "TRACK_B"
}

// EvaluateDeterministicGate executes the State-First hard filter before any LLM token is spent.
func EvaluateDeterministicGate(in GateInput, cfg GateConfig) GateDecision {
	dec := GateDecision{
		Track:        in.Track,
		ProposedSide: "NONE",
	}

	// 1. Macro Event Blackout (-2h to +1h)
	if in.HoursToMacroEvent >= -1.0 && in.HoursToMacroEvent <= 2.0 {
		dec.MacroBlackout = true
		dec.RejectReasons = append(dec.RejectReasons, "MACRO_BLACKOUT_WINDOW")
	}

	// 2. Thin-Coin / Manipulation Blacklist (JELLYJELLY / POPCAT protection)
	if in.Asset.DayNtlVlmUSD < cfg.MinDayVolUSD {
		dec.ThinCoinBlacklisted = true
		dec.RejectReasons = append(dec.RejectReasons, "THIN_COIN_VOL_BELOW_50M")
	}
	if in.L2 != nil {
		minSideDepth := math.Min(in.L2.Top20BidUSD, in.L2.Top20AskUSD)
		if in.TargetNotionalUSD > 0 && minSideDepth < in.TargetNotionalUSD*cfg.MinDepthToNotional {
			dec.ThinCoinBlacklisted = true
			dec.RejectReasons = append(dec.RejectReasons, "THIN_L2_DEPTH_BELOW_25X")
		}
		if in.L2.SpreadBps > cfg.MaxSpreadBps {
			dec.ThinCoinBlacklisted = true
			dec.RejectReasons = append(dec.RejectReasons, "SPREAD_EXCEEDS_15BPS")
		}
	}
	if in.Quant.KyleLambdaPct >= cfg.MaxKyleLambdaPct {
		dec.ThinCoinBlacklisted = true
		dec.RejectReasons = append(dec.RejectReasons, "KYLE_LAMBDA_TOP20_BLACKLIST")
	}

	// 3. Q3 Crash OI Lock (Knife-catcher trap -> hard lock longs on BOTH tracks)
	if in.Quant.OIQuadrant == QuadQ3KnifeCatchTrap {
		dec.CrashOILock = true
		dec.RejectReasons = append(dec.RejectReasons, "CRASH_OI_LOCK_Q3_TRAP")
	}

	// 4. Track-specific directional & breadth gating
	if in.Track == "TRACK_A" {
		if in.Quant.HMMRegime == RegimeChop {
			dec.RejectReasons = append(dec.RejectReasons, "HMM_S2_CHOP_BLOCK_TRACK_A")
		}
		if in.HTF.InMiddleThirdChop {
			dec.RejectReasons = append(dec.RejectReasons, "AL_BROOKS_MIDDLE_THIRD_CHOP")
		}
		if in.HTF.Above20WSMA {
			// Bullish HTF regime
			if in.HTF.W1ProtectProfitMode {
				dec.RejectReasons = append(dec.RejectReasons, "W1_MACD_DEATH_CROSS_PROTECT_PROFIT_NO_ADD")
			} else if in.Quant.OIQuadrant == QuadQ2SqueezeExhaust {
				dec.RejectReasons = append(dec.RejectReasons, "Q2_SQUEEZE_EXHAUST_NO_CHASE_LONG")
			} else if !dec.CrashOILock {
				dec.ProposedSide = "LONG"
			}
		} else {
			// Bearish HTF regime -> apply Stockbee MM T2108 (<20 / <10 / <5) breadth throttle!
			if in.Breadth.TrackAShortsPaused {
				dec.RejectReasons = append(dec.RejectReasons, "STOCKBEE_T2108_BELOW_10_SHORTS_PAUSED")
			} else {
				dec.ProposedSide = "SHORT"
			}
		}
		if in.Quant.BayesPostPTrend < cfg.MinBayesPosterior {
			dec.RejectReasons = append(dec.RejectReasons, "BAYES_POSTERIOR_BELOW_70PCT")
		}
	} else {
		// TRACK_B: Small-size pullback scalps + strictly gated Q4 counter-trend short-term long whitelist
		if in.HTF.Above20WSMA {
			if !dec.CrashOILock && in.Quant.OIQuadrant != QuadQ2SqueezeExhaust {
				dec.ProposedSide = "LONG"
			}
		} else {
			// HTF Bear Market: default is pullback short, UNLESS all 4 Q4 Whitelist hard gates pass!
			q4OIWashout := in.OIChg72hPct <= cfg.Q4MinOIDropPct && in.Asset.FundingHourly < 0 && !dec.CrashOILock
			q4DecayOK := in.MinutesSinceFlushPeak >= cfg.Q4MinHawkesDecayMins && in.Quant.HawkesDecayed && in.SpreadNormalized && in.ReclaimedWickMidpoint
			if q4OIWashout && q4DecayOK {
				dec.TrackBQ4LongWhitelist = true
				dec.ProposedSide = "LONG"
			} else if in.Breadth.Tier == data.BreadthBelow5 {
				dec.RejectReasons = append(dec.RejectReasons, "STOCKBEE_T2108_BELOW_5_HALT_SHORTS")
			} else {
				dec.ProposedSide = "SHORT"
			}
		}
	}

	if dec.ProposedSide == "NONE" && len(dec.RejectReasons) == 0 {
		dec.RejectReasons = append(dec.RejectReasons, "NO_VALID_SETUP")
	}
	dec.Pass = len(dec.RejectReasons) == 0 && dec.ProposedSide != "NONE"
	return dec
}

// MarshalCompact serializes StateVector into compact JSON (~565 tokens).
func (sv *StateVector) MarshalCompact() ([]byte, error) {
	return json.Marshal(sv)
}

// ToNeutralRedTeam strips narrative/framing for the physically isolated Blind Red-Team Agent.
func (sv *StateVector) ToNeutralRedTeam(proposedEntry float64) NeutralRedTeamPayload {
	return NeutralRedTeamPayload{
		Coin:             sv.Meta.Coin,
		Price:            sv.Meta.Price,
		Track:            sv.Meta.Track,
		ProposedSide:     sv.Meta.Side,
		ProposedEntry:    proposedEntry,
		InvalidationPx:   sv.Risk.InvalidationPrice,
		StopLossPx:       sv.Risk.StopLossPrice,
		OIQuadrant:       sv.PerpHoleCard.Quadrant,
		OIChg72hPct:      sv.PerpHoleCard.OIChg72hPct,
		FundingAnnualPct: sv.PerpHoleCard.FundingAnnualPct,
		SpreadBps:        sv.Meta.SpreadBps,
		KylePct:          sv.Meta.KylePct,
		HMMRegime:        sv.Meta.HMMRegime,
		Above20WSMA:      sv.HTF.Above20WSMA,
		BreadthTier:      sv.Macro.Breadth.Tier,
		LiqBelow:         sv.PerpHoleCard.LiqBelow,
		LiqAbove:         sv.PerpHoleCard.LiqAbove,
		RiskEnvelope:     sv.Risk,
	}
}
