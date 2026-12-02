// Package anthropic is the one place alux speaks the Anthropic SDK: it builds the client and
// translates llm's neutral requests and replies to and from the Messages API.
package anthropic

import (
	"context"
	"os"
	"sync"

	"github.com/alexbieg/alux/internal/llm"
	sdk "github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/option"
)

var (
	once   sync.Once
	client sdk.Client
)

// Client is created lazily so that importing this package never reaches for an API key.
func Client() sdk.Client {
	once.Do(func() { client = NewClient() })
	return client
}

// NewClient builds a client from the environment and the auth file.
func NewClient(extra ...option.RequestOption) sdk.Client {
	var opts []option.RequestOption
	if base := os.Getenv("ANTHROPIC_BASE_URL"); base != "" {
		opts = append(opts, option.WithBaseURL(base))
	}
	// The SDK adds x-api-key from ANTHROPIC_API_KEY on its own, which a gateway would read as a
	// second, conflicting credential, so the header is dropped once a token is in use.
	if token := llm.AuthToken(); token != "" {
		opts = append(opts, option.WithAuthToken(token), option.WithHeaderDel("X-Api-Key"))
	} else if key := llm.APIKey(); key != "" {
		// Left unset when nothing resolved, so a missing credential fails inside the SDK the way it
		// always has rather than as an empty key.
		opts = append(opts, option.WithAPIKey(key))
	}
	return sdk.NewClient(append(opts, extra...)...)
}

// Provider is llm.Provider over one SDK client.
type Provider struct {
	client sdk.Client
}

func New(c sdk.Client) *Provider { return &Provider{client: c} }

// NewAt is a provider at baseURL with apiKey, such as a test's mock server; noRetries fails on the first error.
func NewAt(baseURL, apiKey string, noRetries bool) *Provider {
	opts := []option.RequestOption{option.WithBaseURL(baseURL), option.WithAPIKey(apiKey)}
	if noRetries {
		opts = append(opts, option.WithMaxRetries(0))
	}
	return New(sdk.NewClient(opts...))
}

// Default is the provider over the shared client, for any caller not given one.
func Default() *Provider { return New(Client()) }

func (p *Provider) Complete(ctx context.Context, req llm.Request) (llm.Response, error) {
	params, opts := Params(req)
	msg, err := p.client.Messages.New(ctx, params, opts...)
	if err != nil {
		if msg != nil {
			r, _ := Response(*msg)
			return r, err
		}
		return llm.Response{}, err
	}
	return Response(*msg)
}

func (p *Provider) Stream(ctx context.Context, req llm.Request, h llm.StreamHandler) (llm.Response, error) {
	params, opts := Params(req)
	stream := p.client.Messages.NewStreaming(ctx, params, opts...)
	var acc sdk.Message
	// Accumulated before each callback, so a block's kind is known when it closes.
	for stream.Next() {
		event := stream.Current()
		if err := acc.Accumulate(event); err != nil {
			return partial(acc, err)
		}
		switch event.Type {
		case "content_block_delta":
			switch event.Delta.Type {
			case "text_delta":
				if h.OnText != nil {
					h.OnText(event.Delta.Text)
				}
			case "thinking_delta":
				if h.OnThinking != nil {
					h.OnThinking(event.Delta.Thinking)
				}
			}
		case "content_block_stop":
			i := int(event.Index)
			if h.OnBlockEnd != nil && i >= 0 && i < len(acc.Content) {
				h.OnBlockEnd(kindOf(acc.Content[i].Type))
			}
		}
	}
	if err := stream.Err(); err != nil {
		return partial(acc, err)
	}
	return Response(acc)
}

// partial keeps what accumulated before err. A half-built block may not encode, so it falls back
// to the text, model and usage that did arrive.
func partial(acc sdk.Message, err error) (llm.Response, error) {
	r, convErr := Response(acc)
	if convErr != nil {
		r = llm.Response{Model: string(acc.Model), StopReason: llm.StopReason(acc.StopReason), Usage: r.Usage}
		for _, c := range acc.Content {
			if c.Type == "text" {
				r.Blocks = append(r.Blocks, llm.TextBlock(c.Text))
			}
		}
	}
	return r, err
}

func kindOf(t string) llm.BlockKind {
	switch t {
	case "text":
		return llm.BlockText
	case "thinking", "redacted_thinking":
		return llm.BlockThinking
	case "tool_use":
		return llm.BlockToolUse
	}
	return llm.BlockOpaque
}

func (p *Provider) CountTokens(ctx context.Context, req llm.Request) (int64, error) {
	params, opts := CountParams(req)
	res, err := p.client.Messages.CountTokens(ctx, params, opts...)
	if err != nil {
		return 0, err
	}
	return res.InputTokens, nil
}

// ModelWindow is how many input tokens model holds, as the Models API reports it.
func ModelWindow(ctx context.Context, c sdk.Client, model string) (int64, error) {
	info, err := c.Models.Get(ctx, model, sdk.ModelGetParams{})
	if err != nil || info == nil {
		return 0, err
	}
	return info.MaxInputTokens, nil
}

// UseModel errors when the API does not know model, and otherwise makes its window the one
// llm.ContextWindow reports. A nil client is the shared one.
func UseModel(ctx context.Context, c *sdk.Client, model string) error {
	if c == nil {
		shared := Client()
		c = &shared
	}
	n, err := ModelWindow(ctx, *c, model)
	if err != nil {
		return err
	}
	if n > 0 {
		llm.SetDiscoveredWindow(n)
	}
	return nil
}

// UseModel is UseModel over this provider's client.
func (p *Provider) UseModel(ctx context.Context, model string) error {
	return UseModel(ctx, &p.client, model)
}

// DiscoverContextWindow caches what the configured model really holds. Call it in a goroutine and
// never await it: the window is read per request, so a late value lands on the next turn.
func DiscoverContextWindow(ctx context.Context) {
	_ = UseModel(ctx, nil, llm.Model())
}

var _ llm.Provider = (*Provider)(nil)
