package mail

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	defaultResendBaseURL = "https://api.resend.com"
	defaultHTTPTimeout   = 15 * time.Second
	maxErrorBodyBytes    = 4096
)

// ResendSender delivers emails via the Resend HTTP API.
type ResendSender struct {
	apiKey  string
	from    string
	baseURL string
	client  *http.Client
}

// ResendOption customizes a ResendSender.
type ResendOption func(*ResendSender)

// WithBaseURL overrides the Resend API base URL (primarily for tests).
func WithBaseURL(baseURL string) ResendOption {
	return func(s *ResendSender) {
		if trimmed := strings.TrimRight(strings.TrimSpace(baseURL), "/"); trimmed != "" {
			s.baseURL = trimmed
		}
	}
}

// WithHTTPClient overrides the HTTP client used for Resend API calls.
func WithHTTPClient(client *http.Client) ResendOption {
	return func(s *ResendSender) {
		if client != nil {
			s.client = client
		}
	}
}

// NewResendSender constructs a Resend API mail sender.
func NewResendSender(apiKey, from string, opts ...ResendOption) (*ResendSender, error) {
	apiKey = strings.TrimSpace(apiKey)
	from = strings.TrimSpace(from)

	if apiKey == "" {
		return nil, errors.New("resend sender: api key is required")
	}
	if from == "" {
		return nil, errors.New("resend sender: from address is required")
	}

	s := &ResendSender{
		apiKey:  apiKey,
		from:    from,
		baseURL: defaultResendBaseURL,
		client:  &http.Client{Timeout: defaultHTTPTimeout},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}

	return s, nil
}

type resendEmailRequest struct {
	From    string   `json:"from"`
	To      []string `json:"to"`
	Subject string   `json:"subject"`
	HTML    string   `json:"html,omitempty"`
	Text    string   `json:"text,omitempty"`
}

type resendErrorResponse struct {
	StatusCode int    `json:"statusCode"`
	Name       string `json:"name"`
	Message    string `json:"message"`
}

// Send posts an email message to Resend's /emails endpoint.
func (s *ResendSender) Send(ctx context.Context, msg Message) error {
	if len(msg.To) == 0 {
		return errors.New("send email: at least one recipient is required")
	}
	if strings.TrimSpace(msg.Subject) == "" {
		return errors.New("send email: subject is required")
	}
	if strings.TrimSpace(msg.HTML) == "" && strings.TrimSpace(msg.Text) == "" {
		return errors.New("send email: html or text body is required")
	}

	payload := resendEmailRequest{
		From:    s.from,
		To:      msg.To,
		Subject: msg.Subject,
		HTML:    msg.HTML,
		Text:    msg.Text,
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal resend payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.baseURL+"/emails", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build resend request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+s.apiKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("send resend request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= http.StatusOK && resp.StatusCode < http.StatusMultipleChoices {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}

	rawErr, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes))
	var apiErr resendErrorResponse
	if json.Unmarshal(rawErr, &apiErr) == nil && apiErr.Message != "" {
		return fmt.Errorf("resend api error (%d %s): %s", resp.StatusCode, apiErr.Name, apiErr.Message)
	}

	return fmt.Errorf("resend api error (%d): %s", resp.StatusCode, strings.TrimSpace(string(rawErr)))
}
