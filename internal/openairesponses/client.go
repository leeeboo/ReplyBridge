// Package openairesponses sends one tool-free structured request to OpenAI.
// Errors must never propagate credentials, input, or provider response text.
package openairesponses

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"
)

const Model = "gpt-6.3-astra"
const Effort = "medium"

var errResponse = errors.New("OpenAI review unavailable")

type Client struct {
	key       string
	timeout   time.Duration
	Transport http.RoundTripper
}

func New(key string, timeout time.Duration) *Client {
	return &Client{key: key, timeout: timeout}
}

type Request struct {
	Instructions     string
	Format           string
	Input            any
	MaxOutputTokens  int
	MaxResponseBytes int64
}

func (c *Client) Generate(ctx context.Context, req Request) (string, error) {
	input, err := json.Marshal(req.Input)
	if err != nil || c.key == "" || c.timeout <= 0 || req.MaxOutputTokens <= 0 || req.MaxResponseBytes <= 0 {
		return "", errResponse
	}
	body, err := json.Marshal(map[string]any{
		"model": Model, "store": false, "instructions": req.Instructions, "input": string(input),
		"reasoning":         map[string]string{"effort": Effort},
		"max_output_tokens": req.MaxOutputTokens,
		"text":              map[string]any{"format": json.RawMessage(req.Format)},
	})
	if err != nil {
		return "", errResponse
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.openai.com/v1/responses", bytes.NewReader(body))
	if err != nil {
		return "", errResponse
	}
	httpReq.Header.Set("Authorization", "Bearer "+c.key)
	httpReq.Header.Set("Content-Type", "application/json")
	client := http.Client{
		Transport: c.Transport, Timeout: c.timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		return "", errResponse
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", errResponse
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, req.MaxResponseBytes+1))
	if err != nil || int64(len(data)) > req.MaxResponseBytes {
		return "", errResponse
	}
	var response struct {
		Status string
		Error  json.RawMessage
		Output []struct {
			Type, Role, Status string
			Content            []struct{ Type, Text string }
		}
	}
	if json.Unmarshal(data, &response) != nil || response.Status != "completed" ||
		(response.Error != nil && string(response.Error) != "null") {
		return "", errResponse
	}
	var answer string
	for _, item := range response.Output {
		if item.Type == "reasoning" {
			continue
		}
		if item.Type != "message" || item.Role != "assistant" || item.Status != "completed" || answer != "" ||
			len(item.Content) != 1 || item.Content[0].Type != "output_text" || item.Content[0].Text == "" {
			return "", errResponse
		}
		answer = item.Content[0].Text
	}
	if answer == "" {
		return "", errResponse
	}
	return answer, nil
}
