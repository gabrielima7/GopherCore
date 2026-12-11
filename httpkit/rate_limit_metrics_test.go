package httpkit

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"go.uber.org/goleak"
)

func TestRateLimitBypassRespectsCustomMetricsPath(t *testing.T) {
	defer goleak.VerifyNone(t)
	mockLimiter := &mockRateLimiter{allowVal: false}
	r := NewRouter(
		WithMetricsPath("/internal/metrics"),
		WithCustomRateLimiter(mockLimiter),
	)
	r.Get("/metrics", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	// Custom metrics path must bypass rate limiting.
	req := httptest.NewRequest(http.MethodGet, "/internal/metrics", nil)
	rr := httptest.NewRecorder()
	r.ServeHTTP(rr, req)
	if rr.Code == http.StatusTooManyRequests {
		t.Fatalf("expected custom metrics path to bypass rate limiter, got %d", rr.Code)
	}

	// Default /metrics path must NOT bypass rate limiting when MetricsPath is customized.
	req = httptest.NewRequest(http.MethodGet, "/metrics", nil)
	rr = httptest.NewRecorder()
	r.ServeHTTP(rr, req)
	if rr.Code != http.StatusTooManyRequests {
		t.Fatalf("expected /metrics to be rate-limited when MetricsPath is custom, got %d", rr.Code)
	}
}

func TestRateLimitDoesNotBypassMetricsWhenDisabled(t *testing.T) {
	defer goleak.VerifyNone(t)
	mockLimiter := &mockRateLimiter{allowVal: false}
	r := NewRouter(
		WithMetricsPath(""),
		WithCustomRateLimiter(mockLimiter),
	)
	r.Get("/metrics", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	rr := httptest.NewRecorder()
	r.ServeHTTP(rr, req)
	if rr.Code != http.StatusTooManyRequests {
		t.Fatalf("expected /metrics to be rate-limited when metrics are disabled, got %d", rr.Code)
	}
}

func TestNewRouterFractionalRateLimitAllowsBurstOne(t *testing.T) {
	defer goleak.VerifyNone(t)
	r := NewRouter(WithRateLimit(0.5, 0))
	r.Get("/ping", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	req := httptest.NewRequest(http.MethodGet, "/ping", nil)
	rr := httptest.NewRecorder()
	r.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected first request with fractional RateLimit to succeed, got %d", rr.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/ping", nil)
	rr = httptest.NewRecorder()
	r.ServeHTTP(rr, req)
	if rr.Code != http.StatusTooManyRequests {
		t.Fatalf("expected immediate second request to be rate-limited, got %d", rr.Code)
	}
}
