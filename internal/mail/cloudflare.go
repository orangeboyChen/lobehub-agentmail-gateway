package mail

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
)

// Payload holds the Email Sending request for one message.
type Payload struct {
	From    string            `json:"from"`
	To      []string          `json:"to"`
	Subject string            `json:"subject"`
	Text    string            `json:"text,omitempty"`
	HTML    string            `json:"html,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

// Cloudflare is the Email Sending REST API client.
type Cloudflare struct {
	client          *http.Client
	endpoint, token string
}

// NewCloudflare constructs a sender using the supplied HTTP client and endpoint.
func NewCloudflare(client *http.Client, endpoint, token string) Cloudflare {
	return Cloudflare{client, endpoint, token}
}

// Send submits a message and returns the provider message ID and status.
func (c Cloudflare) Send(ctx context.Context, p Payload) (string, string, error) {
	body, _ := json.Marshal(p)
	req, err := http.NewRequestWithContext(ctx, "POST", c.endpoint, bytes.NewReader(body))
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	res, err := c.client.Do(req)
	if err != nil {
		return "", "", err
	}
	defer res.Body.Close()
	var response struct {
		Success bool
		Result  struct {
			ID                string `json:"message_id"`
			Queued, Delivered []string
		}
	}
	result := &response.Result
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&response) != nil || !response.Success || result.ID == "" {
		return "", "", errors.New("sending failed or outcome unknown")
	}
	if len(result.Delivered) > 0 {
		return result.ID, "delivered", nil
	}
	if len(result.Queued) > 0 {
		return result.ID, "queued", nil
	}
	return result.ID, "failed", errors.New("recipient rejected or suppressed")
}
