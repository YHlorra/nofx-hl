package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const DefaultUserAgent = "Mozilla/5.0 (compatible; Google-Agent; +https://developers.google.com/crawling/docs/crawlers-fetchers/google-agent)"

// Usage tracks token and prompt-cache accounting for real cost verification.
type Usage struct {
	InputTokens      int     `json:"input_tokens"`
	CacheReadTokens  int     `json:"cache_read_tokens"`
	CacheWriteTokens int     `json:"cache_write_tokens"`
	OutputTokens     int     `json:"output_tokens"`
	EstimatedCostUSD float64 `json:"estimated_cost_usd"`
}

// Response is a normalized LLM completion response.
type Response struct {
	Content string `json:"content"`
	Model   string `json:"model"`
	Usage   Usage  `json:"usage"`
}

// AIClient is the lean multi-provider interface reused from nofx/mcp (stripped of commercial payment routing).
type AIClient interface {
	Call(ctx context.Context, systemPrompt, userPrompt string) (*Response, error)
	Provider() string
	Model() string
}

// Config configures a provider client (Anthropic Claude or any OpenAI-compatible API: DeepSeek, OpenAI, Gemini, Qwen, etc.).
type Config struct {
	Provider    string // "claude", "deepseek", "openai", "gemini", "custom"
	APIKey      string
	BaseURL     string
	Model       string
	MaxTokens   int
	Temperature float64
	Timeout     time.Duration
	EnableCache bool // Enables Anthropic ephemeral cache_control & OpenAI/DeepSeek prefix-stable system prompt
}

// HTTPClient implements AIClient for both Anthropic native API and OpenAI-compatible APIs.
type HTTPClient struct {
	cfg        Config
	httpClient *http.Client
}

func NewClient(cfg Config) *HTTPClient {
	if cfg.Timeout <= 0 {
		cfg.Timeout = 45 * time.Second
	}
	if cfg.MaxTokens <= 0 {
		cfg.MaxTokens = 1024
	}
	if cfg.BaseURL == "" {
		switch strings.ToLower(cfg.Provider) {
		case "claude", "anthropic":
			cfg.BaseURL = "https://api.anthropic.com/v1/messages"
		case "deepseek":
			cfg.BaseURL = "https://api.deepseek.com/v1/chat/completions"
		case "gemini":
			cfg.BaseURL = "https://generativelanguage.googleapis.com/v1beta/openai/chat/completions"
		default:
			cfg.BaseURL = "https://api.openai.com/v1/chat/completions"
		}
	}
	return &HTTPClient{
		cfg:        cfg,
		httpClient: &http.Client{Timeout: cfg.Timeout},
	}
}

func (c *HTTPClient) Provider() string { return c.cfg.Provider }
func (c *HTTPClient) Model() string    { return c.cfg.Model }

func (c *HTTPClient) Call(ctx context.Context, systemPrompt, userPrompt string) (*Response, error) {
	if strings.TrimSpace(c.cfg.APIKey) == "" {
		return nil, fmt.Errorf("mcp[%s]: API key is empty", c.cfg.Provider)
	}
	if strings.EqualFold(c.cfg.Provider, "claude") || strings.EqualFold(c.cfg.Provider, "anthropic") {
		return c.callClaude(ctx, systemPrompt, userPrompt)
	}
	return c.callOpenAICompat(ctx, systemPrompt, userPrompt)
}

func (c *HTTPClient) callClaude(ctx context.Context, systemPrompt, userPrompt string) (*Response, error) {
	var systemField any = systemPrompt
	if c.cfg.EnableCache {
		// Byte-identical fixed system prefix with Anthropic ephemeral prompt caching.
		systemField = []map[string]any{
			{
				"type":          "text",
				"text":          systemPrompt,
				"cache_control": map[string]string{"type": "ephemeral"},
			},
		}
	}

	payload := map[string]any{
		"model":       c.cfg.Model,
		"max_tokens":  c.cfg.MaxTokens,
		"temperature": c.cfg.Temperature,
		"system":      systemField,
		"messages": []map[string]string{
			{"role": "user", "content": userPrompt},
		},
	}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.BaseURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-api-key", c.cfg.APIKey)
	req.Header.Set("anthropic-version", "2023-06-01")
	req.Header.Set("User-Agent", DefaultUserAgent)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("claude API status %d: %s", resp.StatusCode, string(raw))
	}

	var parsed struct {
		Model   string `json:"model"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		Usage struct {
			InputTokens              int `json:"input_tokens"`
			CacheReadInputTokens     int `json:"cache_read_input_tokens"`
			CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
			OutputTokens             int `json:"output_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, err
	}

	var sb strings.Builder
	for _, blk := range parsed.Content {
		if blk.Type == "text" {
			sb.WriteString(blk.Text)
		}
	}
	u := Usage{
		InputTokens:      parsed.Usage.InputTokens,
		CacheReadTokens:  parsed.Usage.CacheReadInputTokens,
		CacheWriteTokens: parsed.Usage.CacheCreationInputTokens,
		OutputTokens:     parsed.Usage.OutputTokens,
	}
	u.EstimatedCostUSD = EstimateCostUSD(u, 3.0, 0.30, 15.0)
	return &Response{Content: sb.String(), Model: parsed.Model, Usage: u}, nil
}

func (c *HTTPClient) callOpenAICompat(ctx context.Context, systemPrompt, userPrompt string) (*Response, error) {
	payload := map[string]any{
		"model":       c.cfg.Model,
		"max_tokens":  c.cfg.MaxTokens,
		"temperature": c.cfg.Temperature,
		"messages": []map[string]string{
			{"role": "system", "content": systemPrompt},
			{"role": "user", "content": userPrompt},
		},
	}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.BaseURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.cfg.APIKey)
	req.Header.Set("User-Agent", DefaultUserAgent)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("openai-compat[%s] status %d: %s", c.cfg.Provider, resp.StatusCode, string(raw))
	}

	var parsed struct {
		Model   string `json:"model"`
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			PromptTokens        int `json:"prompt_tokens"`
			CompletionTokens    int `json:"completion_tokens"`
			PromptCacheHitToken int `json:"prompt_cache_hit_tokens"`
			PromptTokensDetails struct {
				CachedTokens int `json:"cached_tokens"`
			} `json:"prompt_tokens_details"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, err
	}
	content := ""
	if len(parsed.Choices) > 0 {
		content = parsed.Choices[0].Message.Content
	}
	cached := parsed.Usage.PromptCacheHitToken
	if cached == 0 {
		cached = parsed.Usage.PromptTokensDetails.CachedTokens
	}
	uncached := parsed.Usage.PromptTokens - cached
	if uncached < 0 {
		uncached = 0
	}
	u := Usage{
		InputTokens:     uncached,
		CacheReadTokens: cached,
		OutputTokens:    parsed.Usage.CompletionTokens,
	}
	u.EstimatedCostUSD = EstimateCostUSD(u, 3.0, 0.30, 15.0)
	return &Response{Content: content, Model: parsed.Model, Usage: u}, nil
}

// EstimateTokens gives a conservative English+JSON token estimate (~3.4 chars/token).
func EstimateTokens(text string) int {
	if len(text) == 0 {
		return 0
	}
	return int(float64(len(text))/3.4) + 1
}

// EstimateCostUSD computes USD cost given per-1M rates (input, cacheRead, output).
func EstimateCostUSD(u Usage, inputPer1M, cacheReadPer1M, outputPer1M float64) float64 {
	return (float64(u.InputTokens)*inputPer1M +
		float64(u.CacheReadTokens)*cacheReadPer1M +
		float64(u.CacheWriteTokens)*(inputPer1M*1.25) +
		float64(u.OutputTokens)*outputPer1M) / 1_000_000.0
}
