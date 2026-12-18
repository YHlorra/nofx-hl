package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"nofx-hl/pkg/mcp"
	"nofx-hl/pkg/quant"
	"strings"
)

// Fixed byte-identical system prompts designed for 50%-90% Prompt Caching hit rates.
const MainStrategySystemPrompt = `You are the Main Strategy Arbitrator for a Hyperliquid perpetual futures desk.
Hard Rules:
1. NEVER output a static directional call without a concrete trigger path and explicit invalidation price.
2. You CANNOT modify deterministic_risk_envelope (position size, leverage, stop_loss_price are locked by external code).
3. Focus strictly on narrative reflexivity, Jason Shapiro "news failure", and path-dependent entry triggers.
4. Respect Stockbee T2108 breadth tiers (<20 reduce short aggression, <10 pause swing shorts, <5 halt shorts & prep reversal).
5. Output ONLY valid JSON matching:
{"action":"APPROVE_PLAN|NO_TRADE","confidence_tier":"A+|A|B|NONE","trigger_condition":"exact price/close trigger path","entry_price":0.0,"invalidation_price":0.0,"invalidation_reason":"objective structural falsification","news_failure_signal":"none|bullish_failure|bearish_failure","reflexivity_stage":"early|mid|exhaustion","rationale":"max 2 concise sentences"}`

const BlindRedTeamSystemPrompt = `You are the physically isolated Blind Red-Team Falsification Lawyer.
You DO NOT see the Main Agent's thesis. Assume the proposed trade hits its stop-loss within 48 hours.
Audit ONLY the objective JSON numbers across: (1) OI crowding/quadrant, (2) funding skew, (3) liquidation magnet traps, (4) liquidity/spread/Kyle impact, (5) HTF/breadth conflict.
Output ONLY valid JSON matching:
{"falsification_score":0,"verdict":"PASS|CUT_50PCT|VETO","flaws":["flaw1","flaw2","flaw3"]}
Scoring: 0-49=PASS, 50-74=CUT_50PCT, 75-100=VETO.`

// TradePlan is a path-dependent execution plan (solves the "static direction without trigger/invalidation" flaw).
type TradePlan struct {
	Action             string  `json:"action"` // "APPROVE_PLAN" or "NO_TRADE"
	ConfidenceTier     string  `json:"confidence_tier"`
	TriggerCondition   string  `json:"trigger_condition"`
	EntryPrice         float64 `json:"entry_price"`
	InvalidationPrice  float64 `json:"invalidation_price"`
	InvalidationReason string  `json:"invalidation_reason"`
	NewsFailureSignal  string  `json:"news_failure_signal"`
	ReflexivityStage   string  `json:"reflexivity_stage"`
	Rationale          string  `json:"rationale"`
}

// RedTeamAudit is the blind adversarial check output.
type RedTeamAudit struct {
	FalsificationScore int      `json:"falsification_score"`
	Verdict            string   `json:"verdict"` // "PASS", "CUT_50PCT", "VETO"
	Flaws              []string `json:"flaws"`
}

// ArbitrationResult combines Main Agent plan + Blind Red-Team decision + exact token usage.
type ArbitrationResult struct {
	Plan         TradePlan    `json:"plan"`
	RedTeam      RedTeamAudit `json:"red_team"`
	SizeScale    float64      `json:"size_scale"` // 1.0, 0.5, or 0.0
	MainUsage    mcp.Usage    `json:"main_usage"`
	RedTeamUsage mcp.Usage    `json:"red_team_usage"`
}

// DualArbitrator coordinates the heterogeneous Main Agent + physically isolated Blind Red-Team Agent.
type DualArbitrator struct {
	MainClient    mcp.AIClient
	RedTeamClient mcp.AIClient
}

func NewDualArbitrator(mainClient, redTeamClient mcp.AIClient) *DualArbitrator {
	return &DualArbitrator{
		MainClient:    mainClient,
		RedTeamClient: redTeamClient,
	}
}

// Arbitrate runs Main Strategy Agent on the ~565-token StateVector, then runs Blind Red-Team Agent
// on the stripped NeutralRedTeamPayload (zero prose leakage between agents).
func (a *DualArbitrator) Arbitrate(ctx context.Context, sv *quant.StateVector) (*ArbitrationResult, error) {
	svBytes, err := sv.MarshalCompact()
	if err != nil {
		return nil, err
	}

	mainResp, err := a.MainClient.Call(ctx, MainStrategySystemPrompt, string(svBytes))
	if err != nil {
		return nil, fmt.Errorf("main agent error: %w", err)
	}
	var plan TradePlan
	if err := json.Unmarshal([]byte(extractJSON(mainResp.Content)), &plan); err != nil {
		return nil, fmt.Errorf("main agent invalid JSON: %w", err)
	}

	res := &ArbitrationResult{
		Plan:      plan,
		MainUsage: mainResp.Usage,
		SizeScale: 0.0,
	}

	// Enforce non-empty trigger path & invalidation level (reject static directional calls)
	if plan.Action != "APPROVE_PLAN" || strings.TrimSpace(plan.TriggerCondition) == "" || plan.InvalidationPrice <= 0 {
		res.Plan.Action = "NO_TRADE"
		return res, nil
	}

	// Physical isolation: Blind Red-Team NEVER sees plan.Rationale or news prose!
	neutralPayload := sv.ToNeutralRedTeam(plan.EntryPrice)
	neutralBytes, err := json.Marshal(neutralPayload)
	if err != nil {
		return nil, err
	}

	rtResp, err := a.RedTeamClient.Call(ctx, BlindRedTeamSystemPrompt, string(neutralBytes))
	if err != nil {
		return nil, fmt.Errorf("blind red-team error: %w", err)
	}
	var audit RedTeamAudit
	if err := json.Unmarshal([]byte(extractJSON(rtResp.Content)), &audit); err != nil {
		return nil, fmt.Errorf("blind red-team invalid JSON: %w", err)
	}
	res.RedTeam = audit
	res.RedTeamUsage = rtResp.Usage

	switch {
	case audit.Verdict == "VETO" || audit.FalsificationScore >= 75:
		res.SizeScale = 0.0
	case audit.Verdict == "CUT_50PCT" || audit.FalsificationScore >= 50:
		res.SizeScale = 0.5
	default:
		res.SizeScale = 1.0
	}
	return res, nil
}

func extractJSON(s string) string {
	s = strings.TrimSpace(s)
	start := strings.IndexByte(s, '{')
	end := strings.LastIndexByte(s, '}')
	if start >= 0 && end > start {
		return s[start : end+1]
	}
	return s
}
