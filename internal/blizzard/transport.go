package blizzard

import (
	"log/slog"
	"net/http"
	"time"
)

// LoggingTransport logs every HTTP request with its outcome. It never logs
// headers, so neither the client secret nor access tokens end up in logs.
type LoggingTransport struct {
	Base   http.RoundTripper
	Logger *slog.Logger
}

// RoundTrip implements http.RoundTripper.
func (t *LoggingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	base := t.Base
	if base == nil {
		base = http.DefaultTransport
	}
	start := time.Now()
	resp, err := base.RoundTrip(req)
	attrs := []any{
		"method", req.Method,
		"host", req.URL.Host,
		"path", req.URL.Path,
		"query", req.URL.RawQuery,
		"duration", time.Since(start).Round(time.Millisecond).String(),
	}
	if err != nil {
		t.Logger.Error("api request failed", append(attrs, "error", err)...)
		return nil, err
	}
	attrs = append(attrs, "status", resp.StatusCode, "bytes", resp.ContentLength)
	if resp.StatusCode == http.StatusTooManyRequests {
		attrs = append(attrs, "retry_after", resp.Header.Get("Retry-After"))
	}
	level := slog.LevelInfo
	if resp.StatusCode >= 400 && resp.StatusCode != http.StatusNotFound {
		level = slog.LevelWarn
	}
	t.Logger.Log(req.Context(), level, "api request", attrs...)
	return resp, nil
}
