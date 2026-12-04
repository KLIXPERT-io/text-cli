// Package aigateway is the shared transport for the Vercel AI Gateway.
//
// It exists for the reason internal/firecrawl does: the features built on the
// gateway should not each grow their own HTTP client, their own key
// resolution, and their own idea of what a 402 means. This package owns the
// wire; the callers own what they ask.
//
// It speaks one API today, the Decisions API (POST /v1/decisions), because the
// one feature on it — `text compliance` — asks a decision model yes/no
// questions and wants a calibrated probability back, not prose. A decision
// model cannot hallucinate a quote or a byte offset, which is exactly the
// property a check with exact spans needs: the spans come from this CLI's own
// tokenizer, and the model only says how likely each sentence is to be a
// problem.
package aigateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/KLIXPERT-io/text-cli/internal/errs"
)

const (
	// DefaultBaseURL is the gateway's origin, without the /v1 the endpoint
	// paths carry. Overridable for a proxy in front of it.
	DefaultBaseURL = "https://ai-gateway.vercel.sh"

	// DefaultTimeout bounds one call. A decision model answers in well under a
	// second; the margin is for the gateway's routing and a cold region.
	DefaultTimeout = 30 * time.Second

	// EnvAPIKey is the variable the key is read from. It is Vercel's own
	// documented name, so a shell already set up for their SDKs needs no
	// second export.
	EnvAPIKey = "AI_GATEWAY_API_KEY"
)

// Client is a gateway HTTP client. The zero value is not usable; call New.
// It is safe for concurrent use: nothing mutates it after construction.
type Client struct {
	APIKey  string
	BaseURL string
	Timeout time.Duration
	HTTP    *http.Client
}

// New builds a client. Empty arguments fall back to the defaults.
//
// A trailing /v1 on the base URL is dropped: the dashboard shows the
// OpenAI-compatible base URL with it, people paste that, and doubling it into
// /v1/v1/decisions would be a 404 nobody could explain.
func New(apiKey, baseURL string) *Client {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	base = strings.TrimSuffix(base, "/v1")
	if base == "" {
		base = DefaultBaseURL
	}
	return &Client{
		APIKey:  strings.TrimSpace(apiKey),
		BaseURL: base,
		Timeout: DefaultTimeout,
		HTTP:    &http.Client{},
	}
}

// SetTimeout bounds one call. Zero or negative restores the default: an
// unbounded call is a hung CLI.
func (c *Client) SetTimeout(d time.Duration) {
	if d <= 0 {
		d = DefaultTimeout
	}
	c.Timeout = d
}

// ResolveKey applies the credential precedence: $AI_GATEWAY_API_KEY, then the
// config file. Same order and same reasoning as firecrawl.ResolveKey — the
// environment is what CI and a throwaway shell use to override the durable
// default — and, as there, no flag feeds it.
func ResolveKey(configured string) string {
	if v := strings.TrimSpace(os.Getenv(EnvAPIKey)); v != "" {
		return v
	}
	return strings.TrimSpace(configured)
}

// RequireKey turns a missing credential into the documented error before any
// request is made.
func RequireKey(key string) error {
	if strings.TrimSpace(key) != "" {
		return nil
	}
	return errs.New(errs.CodeAuthMissing, "no Vercel AI Gateway API key").
		WithHint("Set one with `text config set ai_gateway.api_key <key>` or export " + EnvAPIKey +
			". Keys are created in the Vercel dashboard under AI Gateway → API Keys.")
}

// QuestionPredicate is the yes/no question type: the answer is the
// probability that the answer is yes.
const QuestionPredicate = "predicate"

// Question is one question of a decision request.
type Question struct {
	Type         string `json:"type"`
	Name         string `json:"name,omitempty"`
	Instructions string `json:"instructions"`
}

// DecideRequest is the body of POST /v1/decisions. Input is the state every
// question is asked about; the questions are answered independently.
type DecideRequest struct {
	Model     string     `json:"model"`
	Input     string     `json:"input"`
	Questions []Question `json:"questions"`
}

// AnswerRefusal is the answer type of a question the model declined.
const AnswerRefusal = "refusal"

// Answer is one answer, in question order. Probability is set for a
// predicate; a refusal carries only its type and name.
type Answer struct {
	Type        string   `json:"type"`
	Name        string   `json:"name"`
	Probability *float64 `json:"probability,omitempty"`
}

// Usage is the token count the gateway billed.
type Usage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
	TotalTokens  int `json:"total_tokens"`
}

// DecideResponse is the answer to a decision request.
type DecideResponse struct {
	Model            string   `json:"model"`
	Answers          []Answer `json:"answers"`
	Usage            Usage    `json:"usage"`
	ProviderMetadata struct {
		Gateway struct {
			// Cost is a decimal string in US dollars. A string on the wire,
			// because a float would round a sub-cent amount on the way.
			Cost         string `json:"cost"`
			GenerationID string `json:"generationId"`
		} `json:"gateway"`
	} `json:"provider_metadata"`
}

// Cost returns what the call cost in US dollars, or 0 when the gateway did
// not say.
func (r *DecideResponse) Cost() float64 {
	if r == nil {
		return 0
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(r.ProviderMetadata.Gateway.Cost), 64)
	if err != nil || v < 0 {
		return 0
	}
	return v
}

// Decide asks a decision model the request's questions about its input.
func (c *Client) Decide(ctx context.Context, req DecideRequest) (*DecideResponse, error) {
	if err := RequireKey(c.APIKey); err != nil {
		return nil, err
	}
	var out DecideResponse
	if err := c.post(ctx, "/v1/decisions", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) post(ctx context.Context, path string, body, out any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return errs.Newf(errs.CodeGeneric, "encode request: %s", err.Error())
	}

	timeout := c.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+path, bytes.NewReader(b))
	if err != nil {
		return errs.Newf(errs.CodeInvalidArgs, "build request: %s", err.Error())
	}
	req.Header.Set("Authorization", "Bearer "+c.APIKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	client := c.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		// A cancelled parent is the user pressing Ctrl-C, or a sibling call
		// that already failed — not an unreachable network.
		if errors.Is(err, context.Canceled) && ctx.Err() == context.Canceled {
			return errs.New(errs.CodeGeneric, "request cancelled")
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return errs.Newf(errs.CodeNetworkUnreachable, "AI Gateway request timed out after %s", timeout).
				WithHint("Raise the deadline with --timeout, e.g. --timeout 60s.").
				WithRetry(0)
		}
		return errs.Newf(errs.CodeNetworkUnreachable, "reach the AI Gateway: %s", err.Error()).WithRetry(0)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return errs.Newf(errs.CodeNetworkUnreachable, "read AI Gateway response: %s", err.Error()).WithRetry(0)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return translate(resp.StatusCode, raw, resp.Header.Get("Retry-After"), c.APIKey != "")
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return errs.Newf(errs.CodeGeneric, "decode AI Gateway response: %s", err.Error()).
			WithHint("This usually means the API changed shape. Re-run with --verbose and report it.")
	}
	return nil
}

// apiError is the gateway's error envelope. The provider-native shape
// ({"message", "error_type"}) is decoded too, because a provider failure can
// be relayed as-is; every field is optional and the decode is best-effort.
type apiError struct {
	Error struct {
		Message string `json:"message"`
		Type    string `json:"type"`
		Param   string `json:"param"`
		Code    string `json:"code"`
	} `json:"error"`
	Message string `json:"message"`
}

func (e apiError) message() string {
	msg := strings.TrimSpace(e.Error.Message)
	if msg == "" {
		msg = strings.TrimSpace(e.Message)
	}
	if msg != "" && e.Error.Param != "" {
		msg = e.Error.Param + ": " + msg
	}
	return msg
}

// translate maps an HTTP failure onto the CLI's error codes. The split that
// matters to a caller: 402 (credits gone) is not retriable, 429 and 5xx are,
// and a 401 differs on whether a key was sent at all.
func translate(status int, raw []byte, retryAfter string, hadKey bool) *errs.E {
	var api apiError
	_ = json.Unmarshal(raw, &api)
	msg := api.message()
	if msg == "" {
		msg = strings.TrimSpace(string(raw))
	}
	if msg == "" {
		msg = http.StatusText(status)
	}
	// A non-JSON body is an infrastructure page; the status carries the
	// information, the HTML does not.
	if len(msg) > 300 {
		msg = msg[:300] + "…"
	}

	switch {
	case status == http.StatusUnauthorized:
		if !hadKey {
			return errs.Newf(errs.CodeAuthMissing, "AI Gateway rejected an unauthenticated request: %s", msg).
				WithHint("Set a key with `text config set ai_gateway.api_key <key>` or export " + EnvAPIKey + ".")
		}
		return errs.Newf(errs.CodeAuthDenied, "AI Gateway rejected the API key: %s", msg).
			WithHint("Check the key in the Vercel dashboard under AI Gateway → API Keys; a key is deactivated when its owner leaves the team.")

	case status == http.StatusForbidden:
		return errs.Newf(errs.CodeAuthDenied, "AI Gateway refused the request: %s", msg).
			WithHint("The key works but the team's plan or model allowlist does not cover this model. Check the AI Gateway settings in the Vercel dashboard.")

	case status == http.StatusPaymentRequired:
		return errs.Newf(errs.CodeQuotaExceeded, "AI Gateway credits exhausted or budget reached: %s", msg).
			WithHint("Top up AI Gateway credits or raise the budget in the Vercel dashboard.")

	case status == http.StatusTooManyRequests:
		return errs.Newf(errs.CodeRateLimited, "AI Gateway rate limit: %s", msg).
			WithHint("Retry after the reported delay, or lower --concurrency.").
			WithRetry(parseRetryAfter(retryAfter))

	case status == http.StatusNotFound:
		return errs.Newf(errs.CodeInvalidArgs, "AI Gateway: %s", msg).
			WithHint("Check the model id (--model, or `text config set compliance.model <id>`) and ai_gateway.base_url. Decision models are listed at " + DefaultBaseURL + "/v1/models.")

	case status == http.StatusRequestTimeout, status == http.StatusGatewayTimeout:
		return errs.Newf(errs.CodeNetworkUnreachable, "AI Gateway timed out: %s", msg).
			WithHint("Raise the deadline with --timeout.").
			WithRetry(0)

	case status >= 500:
		// 529 is the provider's "overloaded": a 5xx by every other measure.
		return errs.Newf(errs.CodeAPI5xx, "AI Gateway server error (%d): %s", status, msg).WithRetry(0)

	default:
		return errs.Newf(errs.CodeInvalidArgs, "AI Gateway rejected the request (%d): %s", status, msg)
	}
}

// parseRetryAfter reads Retry-After as seconds or an HTTP date. An unreadable
// value is 0: "retriable, delay unknown".
func parseRetryAfter(v string) int {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if n, err := strconv.Atoi(v); err == nil && n >= 0 {
		return n
	}
	if t, err := http.ParseTime(v); err == nil {
		if d := int(time.Until(t).Seconds()); d > 0 {
			return d
		}
	}
	return 0
}
