// SPDX-License-Identifier: Apache-2.0
package sdk

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"
)

// WaitOption configures polling behavior.
type WaitOption func(*waitConfig)

type waitConfig struct {
	maxAttempts int
	sleeper     func(time.Duration)
	holdSeconds int
}

// WithMaxAttempts sets max polling attempts. Each poll holds the server up to the hold time.
func WithMaxAttempts(n int) WaitOption {
	return func(c *waitConfig) { c.maxAttempts = n }
}

// WithSleeper sets custom sleep function for tests.
func WithSleeper(s func(time.Duration)) WaitOption {
	return func(c *waitConfig) { c.sleeper = s }
}

// WithHoldSeconds sets how long one poll may hold the request on the server. The default is 5 s under the client's
// timeout, at most 25 s, so the poll ends before the client gives up on it (C-156; S15-14).
func WithHoldSeconds(n int) WaitOption {
	return func(c *waitConfig) { c.holdSeconds = n }
}

// Wait polls a long-running operation until done, honoring the Retry-After header. A failed Operation returns the
// typed problem it carries, with its own status.
func Wait(ctx context.Context, client *Client, operationName string, opts ...WaitOption) (*Operation, error) {
	base, err := ValidateBaseURL(client.BaseURL)
	if err != nil {
		return nil, err
	}
	encodedName, err := ValidateCanonicalOperationName(operationName)
	if err != nil {
		return nil, err
	}
	cfg := &waitConfig{maxAttempts: 30}
	for _, opt := range opts {
		opt(cfg)
	}
	if cfg.holdSeconds <= 0 {
		cfg.holdSeconds = 25
		if client.Timeout > 0 {
			cfg.holdSeconds = int(client.Timeout/time.Second) - 5
			if cfg.holdSeconds > 25 {
				cfg.holdSeconds = 25
			}
			if cfg.holdSeconds < 1 {
				cfg.holdSeconds = 1
			}
		}
	}

	for attempt := 0; attempt < cfg.maxAttempts; attempt++ {
		var op Operation
		waitURL := base + "/v1/" + encodedName + ":wait?timeout=" + strconv.Itoa(cfg.holdSeconds) + "s"
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, waitURL, nil)
		if err != nil {
			return nil, err
		}
		// Waiting is a read: repeating it is always safe.
		resp, err := client.Do(req, &op, withRepeatSafe(true))
		if err != nil {
			return nil, err
		}

		if op.Done {
			if op.Error != nil {
				if op.Error.Status == 0 {
					op.Error.Status = http.StatusInternalServerError
				}
				return nil, op.Error
			}
			return &op, nil
		}

		delay := 1 * time.Second
		if resp != nil {
			if d, ok := parseRetryAfter(resp.Header.Get("Retry-After"), time.Now()); ok {
				delay = d
			}
		}
		if cfg.sleeper != nil {
			cfg.sleeper(delay)
		} else if err := sleepContext(ctx, delay); err != nil {
			return nil, err
		}
	}
	return nil, fmt.Errorf("operation %s timed out after %d attempts", operationName, cfg.maxAttempts)
}
