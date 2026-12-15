// SPDX-License-Identifier: Apache-2.0
package sdk

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

var (
	projectLRORegex = regexp.MustCompile(`^projects/([a-z0-9-]+)/locations/([a-z0-9-]+)/operations/([A-Za-z0-9._-]+)$`)
	scopedLRORegex  = regexp.MustCompile(`^(organizations|locations)/([a-z0-9-]+)/operations/([A-Za-z0-9._-]+)$`)
)

func hasControlChars(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

func isLoopbackHost(host string) bool {
	lower := strings.ToLower(strings.TrimSpace(host))
	if lower == "localhost" {
		return true
	}
	if ip := net.ParseIP(lower); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

// ValidateBaseURL enforces https:// (or loopback http:// for local lab/test servers) and rejects credentials, queries, fragments, and control characters.
func ValidateBaseURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || hasControlChars(trimmed) {
		return "", errors.New("invalid BaseURL: must be a non-empty URL without control characters")
	}
	cleaned := strings.TrimRight(trimmed, "/")
	parsed, err := url.Parse(cleaned)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return "", fmt.Errorf("invalid BaseURL %q: expected https:// (or loopback http://)", raw)
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", fmt.Errorf("invalid BaseURL %q: credentials, query parameters, and fragments are not allowed", raw)
	}
	if parsed.Scheme == "http" && !isLoopbackHost(parsed.Hostname()) {
		return "", fmt.Errorf("insecure BaseURL %q: http:// is allowed only for loopback addresses; use https://", raw)
	}
	return cleaned, nil
}

// ValidateMetadataURL enforces https:// or link-local 169.254.169.254 / loopback http:// for VM metadata token lookups.
func ValidateMetadataURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || hasControlChars(trimmed) {
		return "", errors.New("invalid metadata URL")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return "", errors.New("invalid metadata URL scheme")
	}
	if parsed.User != nil || parsed.Fragment != "" {
		return "", errors.New("invalid metadata URL components")
	}
	host := parsed.Hostname()
	if parsed.Scheme == "http" && !(isLoopbackHost(host) || host == "169.254.169.254") {
		return "", errors.New("insecure metadata URL: http:// is allowed only for 169.254.169.254 or loopback")
	}
	return trimmed, nil
}

// ValidatePathSegment validates a single path parameter segment and returns its escaped form.
func ValidatePathSegment(value any, name string) (string, error) {
	text := fmt.Sprint(value)
	if text == "" || strings.TrimSpace(text) == "" || text == "." || text == ".." ||
		strings.Contains(text, "/") || strings.Contains(text, "\\") || hasControlChars(text) {
		return "", fmt.Errorf("invalid path parameter %q: disallowed segment", name)
	}
	decoded, err := url.PathUnescape(text)
	if err != nil || decoded == "" || strings.TrimSpace(decoded) == "" || decoded == "." || decoded == ".." ||
		strings.Contains(decoded, "/") || strings.Contains(decoded, "\\") || hasControlChars(decoded) {
		return "", fmt.Errorf("invalid path parameter %q: disallowed encoded segment", name)
	}
	return url.PathEscape(text), nil
}

// ValidateRawPath validates a relative API path before joining onto BaseURL.
func ValidateRawPath(path string) (string, error) {
	if !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") ||
		strings.Contains(path, "\\") || strings.Contains(path, "#") || hasControlChars(path) {
		return "", errors.New("invalid API path: expected a single-slash relative path without backslashes, fragments, or control characters")
	}
	routeOnly := path
	if idx := strings.IndexByte(path, '?'); idx >= 0 {
		routeOnly = path[:idx]
	}
	for _, seg := range strings.Split(routeOnly[1:], "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", errors.New("invalid API path: empty or dot-traversal segments are not allowed")
		}
		decoded, err := url.PathUnescape(seg)
		if err != nil || decoded == "" || decoded == "." || decoded == ".." ||
			strings.Contains(decoded, "/") || strings.Contains(decoded, "\\") || hasControlChars(decoded) {
			return "", errors.New("invalid API path: encoded traversal or slash segments are not allowed")
		}
	}
	return path, nil
}

// ValidateCanonicalOperationName ensures an LRO resource name matches canonical platform operation paths.
func ValidateCanonicalOperationName(opName string) (string, error) {
	if opName == "" || hasControlChars(opName) {
		return "", errors.New("invalid operation name: expected canonical operation resource name")
	}
	if m := projectLRORegex.FindStringSubmatch(opName); m != nil {
		if m[3] == "." || m[3] == ".." {
			return "", errors.New("invalid operation name: dot segments are not allowed")
		}
		return "projects/" + url.PathEscape(m[1]) + "/locations/" + url.PathEscape(m[2]) + "/operations/" + url.PathEscape(m[3]), nil
	}
	if m := scopedLRORegex.FindStringSubmatch(opName); m != nil {
		if m[3] == "." || m[3] == ".." {
			return "", errors.New("invalid operation name: dot segments are not allowed")
		}
		return m[1] + "/" + url.PathEscape(m[2]) + "/operations/" + url.PathEscape(m[3]), nil
	}
	return "", fmt.Errorf("invalid non-canonical operation name %q", opName)
}

func validateHeaderValue(name, value string) error {
	if hasControlChars(value) {
		return fmt.Errorf("header %q must not contain control characters", name)
	}
	return nil
}

func noRedirectClient(base *http.Client) *http.Client {
	if base == nil {
		base = http.DefaultClient
	}
	cloned := *base
	cloned.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return &cloned
}
