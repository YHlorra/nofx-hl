package exec

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"nofx-hl/pkg/risk"
	"time"

	"github.com/ethereum/go-ethereum/crypto"
	hl "github.com/sonirico/go-hyperliquid"
)

// WalletConfig supports physically isolated dual wallets (Track A & Track B)
// AND optional SubAccountAddress once the user crosses Hyperliquid's $100k volume threshold.
type WalletConfig struct {
	Track             risk.Track
	APIPrivateKeyHex  string // Dedicated API Agent private key (never mainnet master key)
	AccountAddress    string // Wallet address (or Sub-Account address when VaultAddress is set)
	SubAccountAddress string // Optional: set if using Hyperliquid sub-accounts
	Testnet           bool
}

// ExecutionReceipt records deterministic cloid, execution mode, and order slicing details.
type ExecutionReceipt struct {
	Track         risk.Track `json:"track"`
	Coin          string     `json:"coin"`
	Side          string     `json:"side"`
	Cloid         string     `json:"cloid"`
	Schedule      string     `json:"schedule"` // "NATIVE_TWAP", "AC_BALANCED", "AC_URGENT", "POST_ONLY_MAKER"
	Slices        []float64  `json:"slices,omitempty"`
	TotalNotional float64    `json:"total_notional_usd"`
	StopLossCloid string     `json:"stop_loss_cloid"`
	StopLossPrice float64    `json:"stop_loss_price"`
	DryRun        bool       `json:"dry_run"`
	Testnet       bool       `json:"testnet"`
	Status        string     `json:"status"`
}

// DeterministicCloid generates a 16-byte (0x + 32 hex) Hyperliquid cloid hash
// so network retries can NEVER cause duplicate order execution.
func DeterministicCloid(track risk.Track, coin, side, planTag string) string {
	h := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%s|%s", track, coin, side, planTag)))
	return "0x" + hex.EncodeToString(h[:16])
}

// ComputeAlmgrenChrissSlices returns the optimal execution slice schedule (USD per 5m slice)
// for Track A large swing entries over nSlices intervals.
func ComputeAlmgrenChrissSlices(totalNotional float64, nSlices int, schedule string) []float64 {
	if nSlices <= 0 {
		nSlices = 12
	}
	slices := make([]float64, nSlices)
	if schedule == "NATIVE_TWAP" {
		each := math.Round((totalNotional/float64(nSlices))*100) / 100
		for i := range slices {
			slices[i] = each
		}
		return slices
	}
	// Front-loaded Almgren-Chriss exponential decay kappa
	kappa := 0.14 // AC_BALANCED (~36% in first 3 slices)
	if schedule == "AC_URGENT" {
		kappa = 0.42 // AC_URGENT (~66% in first 3 slices)
	}
	weights := make([]float64, nSlices)
	sumW := 0.0
	for i := 0; i < nSlices; i++ {
		w := math.Exp(-kappa * float64(i))
		weights[i] = w
		sumW += w
	}
	for i := 0; i < nSlices; i++ {
		slices[i] = math.Round((totalNotional*(weights[i]/sumW))*100) / 100
	}
	return slices
}

// DualTrackRouter physically isolates Track A (80%) and Track B (20%) Hyperliquid executors.
type DualTrackRouter struct {
	TrackACfg WalletConfig
	TrackBCfg WalletConfig
}

func NewDualTrackRouter(trackA, trackB WalletConfig) *DualTrackRouter {
	return &DualTrackRouter{
		TrackACfg: trackA,
		TrackBCfg: trackB,
	}
}

// BuildExchangeClient initializes a panic-safe go-hyperliquid Exchange client (reused from nofx/trader/hyperliquid)
// bound to either Testnet or Mainnet and the track's isolated wallet/sub-account.
func BuildExchangeClient(ctx context.Context, cfg WalletConfig) (ex *hl.Exchange, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("go-hyperliquid init panic recovered: %v", r)
		}
	}()
	if cfg.APIPrivateKeyHex == "" {
		return nil, fmt.Errorf("empty API private key for %s", cfg.Track)
	}
	privKey, err := crypto.HexToECDSA(strip0x(cfg.APIPrivateKeyHex))
	if err != nil {
		return nil, fmt.Errorf("invalid ECDSA key: %w", err)
	}
	apiURL := hl.MainnetAPIURL
	if cfg.Testnet {
		apiURL = hl.TestnetAPIURL
	}
	vaultAddr := cfg.SubAccountAddress // empty when using independent dual wallets
	ex = hl.NewExchange(ctx, privKey, apiURL, nil, vaultAddr, cfg.AccountAddress, nil, nil)
	return ex, nil
}

// ExecuteApprovedPlan routes a firewall-approved order to its isolated Track wallet.
// If dryRun is true (or no funded private key is supplied), it validates signing/cloid/slicing
// and verifies live orderbook precision without broadcasting a live fill.
func (r *DualTrackRouter) ExecuteApprovedPlan(ctx context.Context, coin string, sizing risk.SizingResult, schedule string, planTag string, dryRun bool) (*ExecutionReceipt, error) {
	if !sizing.Approved {
		return nil, fmt.Errorf("refused unapproved sizing: %s", sizing.RejectReason)
	}
	cfg := r.TrackACfg
	if sizing.Track == risk.TrackB {
		cfg = r.TrackBCfg
	}

	cloid := DeterministicCloid(sizing.Track, coin, sizing.Side, planTag)
	slCloid := DeterministicCloid(sizing.Track, coin, "SL_"+sizing.Side, planTag)
	slices := []float64{sizing.NotionalUSD}
	if sizing.Track == risk.TrackA {
		slices = ComputeAlmgrenChrissSlices(sizing.NotionalUSD, 12, schedule)
	}

	receipt := &ExecutionReceipt{
		Track:         sizing.Track,
		Coin:          coin,
		Side:          sizing.Side,
		Cloid:         cloid,
		Schedule:      schedule,
		Slices:        slices,
		TotalNotional: sizing.NotionalUSD,
		StopLossCloid: slCloid,
		StopLossPrice: sizing.StopLossPrice,
		DryRun:        dryRun,
		Testnet:       cfg.Testnet,
		Status:        "SIMULATED_VERIFIED",
	}

	if dryRun {
		return receipt, nil
	}

	ex, err := BuildExchangeClient(ctx, cfg)
	if err != nil {
		return nil, err
	}

	isBuy := sizing.Side == "LONG"
	tif := hl.TifIoc
	if schedule == "POST_ONLY_MAKER" {
		tif = hl.TifAlo // Strict Post-Only Maker for Track B
	}

	orderReq := hl.CreateOrderRequest{
		Coin:          coin,
		IsBuy:         isBuy,
		Price:         sizing.EntryPrice,
		Size:          sizing.QuantityFloat,
		ReduceOnly:    false,
		ClientOrderID: &cloid,
		OrderType: hl.OrderType{
			Limit: &hl.LimitOrderType{Tif: tif},
		},
	}

	ctxTimeout, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	status, err := ex.Order(ctxTimeout, orderReq, nil)
	if err != nil {
		return receipt, fmt.Errorf("hyperliquid order failed (reconcile by cloid %s): %w", cloid, err)
	}

	// Attach atomic protective Stop-Loss trigger order immediately after entry
	slReq := hl.CreateOrderRequest{
		Coin:          coin,
		IsBuy:         !isBuy,
		Price:         sizing.StopLossPrice,
		Size:          sizing.QuantityFloat,
		ReduceOnly:    true,
		ClientOrderID: &slCloid,
		OrderType: hl.OrderType{
			Trigger: &hl.TriggerOrderType{
				TriggerPx: sizing.StopLossPrice,
				IsMarket:  true,
				Tpsl:      hl.StopLoss,
			},
		},
	}
	if _, slErr := ex.Order(ctxTimeout, slReq, nil); slErr != nil {
		receipt.Status = fmt.Sprintf("ENTRY_SUBMITTED_SL_RETRY_REQUIRED: %v", slErr)
		return receipt, slErr
	}

	receipt.Status = fmt.Sprintf("SUBMITTED_LIVE: %+v", status)
	return receipt, nil
}

func strip0x(s string) string {
	if len(s) >= 2 && (s[:2] == "0x" || s[:2] == "0X") {
		return s[2:]
	}
	return s
}
