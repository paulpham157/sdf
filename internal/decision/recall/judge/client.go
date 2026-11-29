package judge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	// DefaultModel is the free model the live command uses when the
	// judge model is unset.
	DefaultModel = "deepseek/deepseek-v4.1-flash-1017-free"
	// DefaultOpenAIBase is the OpenAI-compatible Chat Completions root.
	// The client posts to {base}/chat/completions.
	DefaultOpenAIBase = "https://api.tokenrouter.com/v1"
	// DefaultAnthropicBase is the Anthropic Messages root. The client
	// posts to {base}/v1/messages.
	DefaultAnthropicBase = "https://api.tokenrouter.com"
	// DefaultKeyEnv is the environment variable the command reads when
	// --judge-key-env is unset. The key is not a flag value.
	DefaultKeyEnv = "TOKENROUTER_API_KEY"

	judgeTimeout = 90 * time.Second
	maxTokens    = 2048
)

// Client completes one chat turn and returns the assistant text.
type Client interface {
	Complete(ctx context.Context, system, user string) (string, error)
}

// Config selects a provider. APIKey is held in memory for the request
// header and is redacted from errors. An empty APIKey is refused.
type Config struct {
	Provider   string
	BaseURL    string
	Model      string
	APIKey     string
	HTTPClient *http.Client
}

type endpoint struct {
	provider string
	model    string
	url      string
	key      string
	client   *http.Client
}

// NewClient builds an OpenAI Chat Completions client or an Anthropic
// Messages client. provider is openai or anthropic. An empty provider
// is openai.
func NewClient(cfg Config) (Client, error) {
	cfg.APIKey = strings.TrimSpace(cfg.APIKey)
	if cfg.APIKey == "" {
		return nil, errors.New("judge API key is empty")
	}
	switch cfg.Provider {
	case "", "openai":
		cfg.Provider = "openai"
		if cfg.BaseURL == "" {
			cfg.BaseURL = DefaultOpenAIBase
		}
	case "anthropic":
		if cfg.BaseURL == "" {
			cfg.BaseURL = DefaultAnthropicBase
		}
	default:
		return nil, fmt.Errorf("judge provider %q", cfg.Provider)
	}
	if cfg.Model == "" {
		cfg.Model = DefaultModel
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	if err := validateBase(cfg.BaseURL); err != nil {
		return nil, err
	}
	post := cfg.BaseURL + "/chat/completions"
	if cfg.Provider == "anthropic" {
		post = cfg.BaseURL + "/v1/messages"
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{
			Timeout: judgeTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	return &endpoint{provider: cfg.Provider, model: cfg.Model, url: post, key: cfg.APIKey, client: hc}, nil
}

func (e *endpoint) Complete(ctx context.Context, system, user string) (string, error) {
	var body []byte
	var err error
	if e.provider == "anthropic" {
		body, err = json.Marshal(map[string]any{
			"model":       e.model,
			"max_tokens":  maxTokens,
			"temperature": 0,
			"system":      system,
			"messages":    []map[string]string{{"role": "user", "content": user}},
		})
	} else {
		body, err = json.Marshal(map[string]any{
			"model":           e.model,
			"temperature":     0,
			"seed":            284,
			"max_tokens":      maxTokens,
			"response_format": map[string]string{"type": "json_object"},
			"messages": []map[string]string{
				{"role": "system", "content": system},
				{"role": "user", "content": user},
			},
		})
	}
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.url, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if e.provider == "anthropic" {
		req.Header.Set("x-api-key", e.key)
		req.Header.Set("anthropic-version", "2023-06-01")
	} else {
		req.Header.Set("Authorization", "Bearer "+e.key)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("judge request: %s", redact(err.Error(), e.key))
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", fmt.Errorf("judge response: %s", redact(err.Error(), e.key))
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("judge HTTP %d: %s", resp.StatusCode, redact(truncate(string(raw), 400), e.key))
	}
	text, err := assistantText(e.provider, raw)
	if err != nil {
		return "", errors.New(redact(err.Error(), e.key))
	}
	if strings.TrimSpace(text) == "" {
		return "", errors.New("judge response is empty")
	}
	return text, nil
}

func assistantText(provider string, raw []byte) (string, error) {
	if provider == "anthropic" {
		var resp struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(raw, &resp); err != nil {
			return "", fmt.Errorf("judge response JSON: %w", err)
		}
		if resp.Error != nil && resp.Error.Message != "" {
			return "", fmt.Errorf("judge error: %s", truncate(resp.Error.Message, 400))
		}
		var b strings.Builder
		for _, part := range resp.Content {
			if part.Type == "" || part.Type == "text" {
				b.WriteString(part.Text)
			}
		}
		return b.String(), nil
	}
	var resp struct {
		Choices []struct {
			Message struct {
				Content flexibleText `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return "", fmt.Errorf("judge response JSON: %w", err)
	}
	if resp.Error != nil && resp.Error.Message != "" {
		return "", fmt.Errorf("judge error: %s", truncate(resp.Error.Message, 400))
	}
	if len(resp.Choices) == 0 {
		return "", errors.New("judge response has no choices")
	}
	return string(resp.Choices[0].Message.Content), nil
}

// flexibleText accepts a string or an array of {text} parts.
type flexibleText string

func (c *flexibleText) UnmarshalJSON(b []byte) error {
	if len(b) == 0 || string(b) == "null" {
		return nil
	}
	if b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*c = flexibleText(s)
		return nil
	}
	var parts []struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(b, &parts); err != nil {
		return err
	}
	var bld strings.Builder
	for _, p := range parts {
		bld.WriteString(p.Text)
	}
	*c = flexibleText(bld.String())
	return nil
}

func validateBase(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return fmt.Errorf("judge base URL %q is not an http(s) URL", raw)
	}
	if u.Scheme == "https" {
		return nil
	}
	host := u.Hostname()
	if strings.EqualFold(host, "localhost") {
		return nil
	}
	ip := net.ParseIP(host)
	if ip != nil && ip.IsLoopback() {
		return nil
	}
	return fmt.Errorf("judge base URL %q uses http to a non-loopback host", raw)
}

func redact(s, key string) string {
	if key != "" {
		s = strings.ReplaceAll(s, key, "[redacted]")
	}
	return s
}

func truncate(s string, n int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// Runner judges one case. Cached is the runner the command uses.
type Runner interface {
	Judge(ctx context.Context, c Case) (Outcome, error)
}

// Cached calls Client on a cache miss and stores a validated verdict.
// An invalid model response is not cached. Transport errors are returned
// to the caller. Invalid JSON is an Outcome with Invalid set and a nil
// error, so a scored run can keep its deterministic counts.
type Cached struct {
	Client   Client
	Cache    *Cache
	Model    string
	Provider string
}

// Judge labels c. The deterministic counts inside c are left unchanged.
func (c *Cached) Judge(ctx context.Context, cas Case) (Outcome, error) {
	if err := cas.Check(); err != nil {
		return Outcome{}, err
	}
	body, err := cas.JSON()
	if err != nil {
		return Outcome{}, err
	}
	key := cacheKey(c.Provider, c.Model, body)
	if c.Cache != nil {
		if v, ok := c.Cache.Get(key); ok {
			out, err := Apply(cas, v)
			if err == nil {
				out.CacheHit = true
				return out, nil
			}
		}
	}
	if c.Client == nil {
		return Outcome{}, errors.New("judge client is nil")
	}
	raw, err := c.Client.Complete(ctx, SystemPrompt(), string(body))
	if err != nil {
		return Outcome{}, err
	}
	v, err := Parse(raw)
	if err != nil {
		return Outcome{Invalid: true, InvalidReason: err.Error()}, nil
	}
	out, err := Apply(cas, v)
	if err != nil {
		return Outcome{Invalid: true, InvalidReason: err.Error()}, nil
	}
	if c.Cache != nil {
		_ = c.Cache.Put(key, c.Provider, c.Model, v)
	}
	return out, nil
}
