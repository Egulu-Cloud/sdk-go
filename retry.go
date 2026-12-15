// SPDX-License-Identifier: Apache-2.0
package sdk

import (
	"context"
	"encoding/json"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// The one client retry policy (C-156; ADR-0102 section 5). The TypeScript and Python SDKs implement the same rules:
//   - capped exponential backoff with full jitter: delay = random(0, min(10 s, base * 2^attempt)), base 200 ms;
//   - Retry-After in both forms (delta-seconds and HTTP-date) wins over the backoff, capped at 60 s;
//   - 429 and 503 retry unless the problem says retryable=false; any other status retries only when the problem
//     says retryable=true (409 request-in-progress, operation-in-progress);
//   - a transport error or a timeout retries only a call that is safe to repeat: a read, a mutation that declares
//     requestId in the contract, or one the caller gave an explicit requestId (C-073);
//   - every sleep ends when the caller's context is done.
const (
	retryBase       = 200 * time.Millisecond
	retryCap        = 10 * time.Second
	retryAfterCap   = 60 * time.Second
	maxBackoffShift = 30
)

// backoffDelay is the full-jitter exponential backoff for the zero-based retry number. jitter maps a ceiling to a
// delay in [0, ceiling); nil means uniform random.
func backoffDelay(attempt int, base time.Duration, jitter func(time.Duration) time.Duration) time.Duration {
	if attempt > maxBackoffShift {
		attempt = maxBackoffShift
	}
	ceiling := base << uint(attempt)
	if ceiling <= 0 || ceiling > retryCap {
		ceiling = retryCap
	}
	if jitter == nil {
		jitter = func(max time.Duration) time.Duration {
			if max <= 0 {
				return 0
			}
			return rand.N(max)
		}
	}
	return jitter(ceiling)
}

// parseRetryAfter reads Retry-After (delta-seconds or HTTP-date), capped; ok is false when absent or unusable.
func parseRetryAfter(value string, now time.Time) (time.Duration, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, false
	}
	var d time.Duration
	if sec, err := strconv.ParseFloat(value, 64); err == nil {
		if sec < 0 {
			return 0, false
		}
		d = time.Duration(sec * float64(time.Second))
	} else if at, err := http.ParseTime(value); err == nil {
		d = at.Sub(now)
	} else {
		return 0, false
	}
	if d < 0 {
		d = 0
	}
	if d > retryAfterCap {
		d = retryAfterCap
	}
	return d, true
}

// sleepContext sleeps for d, returning the context's error as soon as it is done.
func sleepContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// shouldRetryStatus decides whether an HTTP answer is retried; retryable is the problem document's flag, nil when absent.
func shouldRetryStatus(status int, retryable *bool) bool {
	if status == http.StatusTooManyRequests || status == http.StatusServiceUnavailable {
		return retryable == nil || *retryable
	}
	return retryable != nil && *retryable
}

// problemRetryable reads the retryable flag of a problem document; nil when the body has none.
func problemRetryable(body []byte) *bool {
	if len(body) == 0 {
		return nil
	}
	var probe struct {
		Retryable *bool `json:"retryable"`
	}
	if err := json.Unmarshal(body, &probe); err != nil {
		return nil
	}
	return probe.Retryable
}

// declaresRequestID reports whether the contract lets this operation carry a requestId.
func declaresRequestID(meta OperationMeta) bool {
	for _, p := range meta.Parameters {
		if p.Name == "requestId" || strings.EqualFold(p.Name, "idempotency-key") {
			return true
		}
	}
	return false
}
