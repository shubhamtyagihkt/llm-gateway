// Package openai implements the gateway Provider interface for OpenAI's
// Chat Completions API and compatible servers such as vLLM or Ollama.
package openai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/shubhamtyagihkt/llm-gateway/internal/providers"
)

type Provider struct {
	baseURL string
	apiKey  string
	client  *http.Client
	retries int
}

// New creates an OpenAI-compatible adapter. baseURL may include /v1.
func New(baseURL, apiKey string, client *http.Client) *Provider {
	if client == nil {
		client = &http.Client{Timeout: 60 * time.Second}
	}
	return &Provider{baseURL: strings.TrimRight(baseURL, "/"), apiKey: apiKey, client: client, retries: 2}
}

type UpstreamError struct {
	StatusCode int
	Message    string
}

func (e *UpstreamError) Error() string {
	return fmt.Sprintf("upstream: status %d: %s", e.StatusCode, e.Message)
}
func (e *UpstreamError) Retryable() bool {
	return e.StatusCode == http.StatusTooManyRequests || e.StatusCode >= 500
}

type request struct {
	Model    string              `json:"model"`
	Messages []providers.Message `json:"messages"`
	Stream   bool                `json:"stream"`
}
type response struct {
	ID      string `json:"id"`
	Model   string `json:"model"`
	Choices []struct {
		Message providers.Message `json:"message"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
	} `json:"usage"`
}

func (p *Provider) ChatCompletion(ctx context.Context, req providers.UnifiedRequest) (providers.UnifiedResponse, error) {
	body, err := json.Marshal(request{Model: req.Model, Messages: req.Messages})
	if err != nil {
		return providers.UnifiedResponse{}, fmt.Errorf("openai: encode request: %w", err)
	}
	var upstream response
	if err := p.doJSON(ctx, body, &upstream); err != nil {
		return providers.UnifiedResponse{}, err
	}
	if len(upstream.Choices) == 0 {
		return providers.UnifiedResponse{}, fmt.Errorf("openai: upstream returned no choices")
	}
	return providers.UnifiedResponse{ID: upstream.ID, Model: upstream.Model, Message: upstream.Choices[0].Message, Usage: providers.Usage{InputTokens: upstream.Usage.PromptTokens, OutputTokens: upstream.Usage.CompletionTokens}}, nil
}

func (p *Provider) StreamChatCompletion(ctx context.Context, req providers.UnifiedRequest) (<-chan providers.StreamChunk, error) {
	body, err := json.Marshal(request{Model: req.Model, Messages: req.Messages, Stream: true})
	if err != nil {
		return nil, fmt.Errorf("openai: encode stream request: %w", err)
	}
	httpReq, err := p.newRequest(ctx, body)
	if err != nil {
		return nil, err
	}
	resp, err := p.client.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("openai: request: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		defer resp.Body.Close()
		return nil, readError(resp)
	}
	chunks := make(chan providers.StreamChunk)
	go func() {
		defer close(chunks)
		defer resp.Body.Close()
		scanner := bufio.NewScanner(resp.Body)
		// Upstream chunks can be larger than bufio.Scanner's default 64 KiB.
		scanner.Buffer(make([]byte, 4096), 1<<20)
		for scanner.Scan() {
			line := scanner.Text()
			if !strings.HasPrefix(line, "data: ") {
				continue
			}
			data := strings.TrimPrefix(line, "data: ")
			if data == "[DONE]" {
				chunks <- providers.StreamChunk{Done: true}
				return
			}
			var event struct {
				Choices []struct {
					Delta struct {
						Content string `json:"content"`
					} `json:"delta"`
				} `json:"choices"`
			}
			if json.Unmarshal([]byte(data), &event) == nil && len(event.Choices) > 0 && event.Choices[0].Delta.Content != "" {
				select {
				case chunks <- providers.StreamChunk{Delta: event.Choices[0].Delta.Content}:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	return chunks, nil
}

func (p *Provider) doJSON(ctx context.Context, body []byte, out any) error {
	var last error
	for attempt := 0; attempt <= p.retries; attempt++ {
		req, err := p.newRequest(ctx, body)
		if err != nil {
			return err
		}
		resp, err := p.client.Do(req)
		if err == nil && resp.StatusCode >= 200 && resp.StatusCode < 300 {
			err = json.NewDecoder(resp.Body).Decode(out)
			resp.Body.Close()
			if err == nil {
				return nil
			}
			last = fmt.Errorf("openai: decode response: %w", err)
		} else if err == nil {
			last = readError(resp)
			resp.Body.Close()
		} else {
			last = fmt.Errorf("openai: request: %w", err)
		}
		if !retryable(last) || attempt == p.retries {
			break
		}
		select {
		case <-time.After(time.Duration(1<<attempt) * 100 * time.Millisecond):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return last
}

func (p *Provider) newRequest(ctx context.Context, body []byte) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("openai: create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if p.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+p.apiKey)
	}
	return req, nil
}

func readError(resp *http.Response) error {
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
	return &UpstreamError{StatusCode: resp.StatusCode, Message: strings.TrimSpace(string(data))}
}
func retryable(err error) bool {
	if e, ok := err.(*UpstreamError); ok {
		return e.Retryable()
	}
	return true
}
