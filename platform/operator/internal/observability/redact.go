// Package observability provides structured logging, metrics, tracing and
// secret redaction for OperatorCore.
package observability

import (
	"regexp"
	"strings"
)

// Redacted replaces sensitive values in logs, Events, conditions, errors and
// API responses.
const Redacted = "[REDACTED]"

var (
	reAuthorization = regexp.MustCompile(`(?i)(authorization\s*[:=]\s*(?:bearer\s+)?)[^\s,;"]+`)
	reBearer        = regexp.MustCompile(`(?i)(bearer\s+)[A-Za-z0-9._~+/=-]+`)
	reKeyValue      = regexp.MustCompile(`(?i)(token|password|passwd|secret|api[_-]?key|access[_-]?key|credential|private[_-]?key)s?\s*[:=]\s*["']?[^\s"',;]+["']?`)
	reAWSKey        = regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`)
	reJWT           = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\b`)
	rePEM           = regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----.*?-----END [A-Z ]*PRIVATE KEY-----`)
)

// Redact scrubs credentials, tokens, keys and other secret material from s.
// It is idempotent and safe to apply to every message before it reaches logs,
// Events, conditions or API responses (NFR7.4).
func Redact(s string) string {
	if s == "" {
		return s
	}
	out := s
	out = rePEM.ReplaceAllString(out, Redacted)
	out = reAuthorization.ReplaceAllString(out, "${1}"+Redacted)
	out = reBearer.ReplaceAllString(out, "${1}"+Redacted)
	out = reJWT.ReplaceAllString(out, Redacted)
	out = reAWSKey.ReplaceAllString(out, Redacted)
	out = reKeyValue.ReplaceAllStringFunc(out, func(match string) string {
		idx := strings.IndexAny(match, ":=")
		if idx < 0 {
			return Redacted
		}
		return strings.TrimSpace(match[:idx]) + "=" + Redacted
	})
	return out
}

// RedactMap returns a redacted copy of a string map.
func RedactMap(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		if isSensitiveKey(k) {
			out[k] = Redacted
			continue
		}
		out[k] = Redact(v)
	}
	return out
}

// RedactValue redacts a log value while preserving its type where safe.
func RedactValue(v interface{}) interface{} {
	switch t := v.(type) {
	case string:
		return Redact(t)
	case error:
		return Redact(t.Error())
	case map[string]string:
		return RedactMap(t)
	default:
		return v
	}
}

func isSensitiveKey(k string) bool {
	lower := strings.ToLower(k)
	for _, needle := range []string{"token", "password", "passwd", "secret", "apikey", "api_key", "credential", "privatekey", "private_key"} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}
