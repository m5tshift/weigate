package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Mock is a client of the control API of merchant-mock
// (contracts/openapi/merchant-mock.yaml). The secret is never put into errors.
type Mock struct {
	base string
	http *http.Client
}

// NewMock returns a client; hc may be nil.
func NewMock(baseURL string, hc *http.Client) *Mock {
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	return &Mock{base: strings.TrimRight(baseURL, "/"), http: hc}
}

// SecretVersion returns the current secret version of the endpoint, 0 if there is none.
func (m *Mock) SecretVersion(ctx context.Context, endpoint string) (int, error) {
	status, body, err := m.do(ctx, http.MethodGet, endpoint, "", nil)
	if err != nil {
		return 0, err
	}
	if status == http.StatusNotFound {
		return 0, nil
	}
	if status != http.StatusOK {
		return 0, fmt.Errorf("merchant-mock: GET endpoint %s: HTTP %d", endpoint, status)
	}
	var v struct {
		SecretVersion *int `json:"secretVersion"`
	}
	if err := json.Unmarshal(body, &v); err != nil {
		return 0, fmt.Errorf("merchant-mock: decode endpoint %s: %w", endpoint, err)
	}
	if v.SecretVersion == nil {
		return 0, nil
	}
	return *v.SecretVersion, nil
}

// SetSecret sets the secret of the endpoint, creating the endpoint if needed.
func (m *Mock) SetSecret(ctx context.Context, endpoint string, version int, secret string) error {
	payload, err := json.Marshal(map[string]any{"version": version, "secret": secret})
	if err != nil {
		return err
	}
	status, _, err := m.do(ctx, http.MethodPut, endpoint, "/secret", payload)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("merchant-mock: set secret of %s: HTTP %d", endpoint, status)
	}
	return nil
}

func (m *Mock) do(ctx context.Context, method, endpoint, suffix string, payload []byte) (int, []byte, error) {
	u := m.base + "/control/endpoints/" + url.PathEscape(endpoint) + suffix
	req, err := http.NewRequestWithContext(ctx, method, u, bytes.NewReader(payload))
	if err != nil {
		return 0, nil, err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := m.http.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("merchant-mock: %s %s: %w", method, endpoint, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, body, err
}
