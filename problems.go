// SPDX-License-Identifier: Apache-2.0
package sdk

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// ProblemFieldError represents a single invalid field in an RFC 9457 problem.
type ProblemFieldError struct {
	Field   string `json:"field,omitempty"`
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
}

// ProblemError represents an RFC 9457 application/problem+json error (ADR-0102 §5).
type ProblemError struct {
	Type      string              `json:"type,omitempty"`
	Title     string              `json:"title,omitempty"`
	Status    int                 `json:"status"`
	Detail    string              `json:"detail,omitempty"`
	Instance  string              `json:"instance,omitempty"`
	Code      string              `json:"code,omitempty"`
	Retryable bool                `json:"retryable"`
	RequestID string              `json:"requestId,omitempty"`
	TraceID   string              `json:"traceId,omitempty"`
	Errors    []ProblemFieldError `json:"errors,omitempty"`
}

func (e *ProblemError) Error() string {
	msg := e.Detail
	if msg == "" {
		msg = e.Title
	}
	code := e.Code
	if code == "" {
		code = "internal"
	}
	return fmt.Sprintf("[%s] %s (status: %d)", code, msg, e.Status)
}

// ParseProblem decodes an RFC 9457 problem body or generates a default ProblemError.
func ParseProblem(status int, body []byte, header http.Header) *ProblemError {
	var prob ProblemError
	if len(body) > 0 {
		_ = json.Unmarshal(body, &prob)
	}

	prob.Status = status
	if prob.Code == "" {
		prob.Code = defaultCodeForStatus(status)
	}
	if prob.Title == "" {
		prob.Title = defaultTitleForStatus(status)
	}
	if prob.Type == "" {
		prob.Type = fmt.Sprintf("https://api.egulu.cloud/problems/%s", prob.Code)
	}
	if prob.RequestID == "" && header != nil {
		for _, k := range []string{"X-Request-Id", "Request-Id"} {
			if v := header.Get(k); v != "" {
				prob.RequestID = v
				break
			}
		}
	}
	if !prob.Retryable && (status == http.StatusTooManyRequests || status == http.StatusServiceUnavailable) {
		prob.Retryable = true
	}

	return &prob
}

func defaultCodeForStatus(status int) string {
	switch status {
	case 400:
		return "invalid-argument"
	case 401:
		return "unauthenticated"
	case 402:
		return "spend-cap-reached"
	case 403:
		return "permission-denied"
	case 404:
		return "not-found"
	case 409:
		return "already-exists"
	case 412:
		return "failed-precondition"
	case 422:
		return "request-id-reused"
	case 429:
		return "rate-limited"
	case 500:
		return "internal"
	case 501:
		return "not-implemented"
	case 503:
		return "unavailable"
	case 504:
		return "deadline-exceeded"
	default:
		return "internal"
	}
}

func defaultTitleForStatus(status int) string {
	return strings.TrimSpace(http.StatusText(status))
}
