package localserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
)

var probeClient = &http.Client{
	Timeout: probeTimeout,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

// probe returns a nonzero status if an HTTP server responded. An occupied
// endpoint is eligible for reuse only when its response names the exact model.
func (e endpoint) probe(ctx context.Context) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, e.modelsURL, nil)
	if err != nil {
		return 0, fmt.Errorf("create the local server probe: %w", err)
	}
	if e.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+e.APIKey)
		req.Header.Set("x-api-key", e.APIKey)
	}
	req.Header.Set("anthropic-version", "2023-06-01")
	res, err := probeClient.Do(req)
	if err != nil {
		return 0, fmt.Errorf("contact the local server: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return res.StatusCode, fmt.Errorf("the local server returned HTTP %d for /v1/models", res.StatusCode)
	}
	var models struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&models); err != nil {
		return res.StatusCode, errors.New("the local server returned an invalid /v1/models response")
	}
	for _, model := range models.Data {
		if model.ID == e.Model {
			return res.StatusCode, nil
		}
	}
	return res.StatusCode, fmt.Errorf("the local server does not list model %q", e.Model)
}
