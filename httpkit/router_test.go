package httpkit

import (
	"context"
	"errors"
	"go.uber.org/goleak"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"syscall"
	"testing"
	"time"
)

func mustCloseRouterTest(t *testing.T, closer interface{ Close() error }) {
	t.Helper()
	if err := closer.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
		t.Fatalf("close failed: %v", err)
	}
}

func TestNewRouter(t *testing.T) {
	defer goleak.VerifyNone(t)
	r := NewRouter(
		WithCORS("https://example.com"),
		WithRateLimit(1000, 2000),
		WithLogger(false),
	)
	if r == nil {
		t.Fatal("expected non-nil router")
	}

	// Add a test route.
	r.Get("/test", func(w http.ResponseWriter, r *http.Request) {
		Ok(w, map[string]string{"status": "ok"})
	})

	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	rr := httptest.NewRecorder()
	r.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rr.Code)
	}

	// Security headers should be set.
	if rr.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("expected security headers")
	}
}

func TestNewRouter_TableDriven(t *testing.T) {
	defer goleak.VerifyNone(t)
	tests := []struct {
		name string
		opts []RouterOption
	}{
		{"no options provided", nil},
		{"slice with nil options safety", []RouterOption{nil, WithLogger(false), nil}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := NewRouter(tt.opts...)
			if r == nil {
				t.Fatal("expected non-nil router")
			}
		})
	}
}

func TestRouterMetricsRegistration(t *testing.T) {
	defer goleak.VerifyNone(t)
	tests := []struct {
		name         string
		metricsPath  string
		expectedCode int
	}{
		{
			name:         "MetricsEnabled",
			metricsPath:  "/metrics",
			expectedCode: http.StatusOK,
		},
		{
			name:         "MetricsDisabled",
			metricsPath:  "",
			expectedCode: http.StatusNotFound,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := NewRouter(
				WithMetricsPath(tt.metricsPath),
				WithLogger(false),
			)
			if r == nil {
				t.Fatal("expected non-nil router")
			}

			req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
			rr := httptest.NewRecorder()
			r.ServeHTTP(rr, req)

			if rr.Code != tt.expectedCode {
				t.Fatalf("expected %d for metrics path, got %d", tt.expectedCode, rr.Code)
			}
		})
	}
}

func TestRouterOptions(t *testing.T) {
	defer goleak.VerifyNone(t)
	tests := []struct {
		name     string
		opts     []RouterOption
		validate func(*testing.T, RouterConfig)
	}{
		{
			name: "WithReadTimeout",
			opts: []RouterOption{WithReadTimeout(10 * time.Second)},
			validate: func(t *testing.T, cfg RouterConfig) {
				if cfg.ReadTimeout != 10*time.Second {
					t.Errorf("expected 10s, got %v", cfg.ReadTimeout)
				}
			},
		},
		{
			name: "WithReadHeaderTimeout",
			opts: []RouterOption{WithReadHeaderTimeout(3 * time.Second)},
			validate: func(t *testing.T, cfg RouterConfig) {
				if cfg.ReadHeaderTimeout != 3*time.Second {
					t.Errorf("expected 3s, got %v", cfg.ReadHeaderTimeout)
				}
			},
		},
		{
			name: "WithWriteTimeout",
			opts: []RouterOption{WithWriteTimeout(12 * time.Second)},
			validate: func(t *testing.T, cfg RouterConfig) {
				if cfg.WriteTimeout != 12*time.Second {
					t.Errorf("expected 12s, got %v", cfg.WriteTimeout)
				}
			},
		},
		{
			name: "WithIdleTimeout",
			opts: []RouterOption{WithIdleTimeout(120 * time.Second)},
			validate: func(t *testing.T, cfg RouterConfig) {
				if cfg.IdleTimeout != 120*time.Second {
					t.Errorf("expected 120s, got %v", cfg.IdleTimeout)
				}
			},
		},
		{
			name: "WithNilOption",
			opts: []RouterOption{nil},
			validate: func(t *testing.T, cfg RouterConfig) {
				// Should not panic, and defaults should remain intact
				defaults := DefaultRouterConfig()
				if cfg.ReadTimeout != defaults.ReadTimeout {
					t.Errorf("expected default %v, got %v", defaults.ReadTimeout, cfg.ReadTimeout)
				}
			},
		},
		{
			name: "WithMetricsPath",
			opts: []RouterOption{WithMetricsPath("/metrics")},
			validate: func(t *testing.T, cfg RouterConfig) {
				if cfg.MetricsPath != "/metrics" {
					t.Errorf("expected /metrics, got %v", cfg.MetricsPath)
				}
			},
		},
		{
			name: "WithTrustProxy",
			opts: []RouterOption{WithTrustProxy(true)},
			validate: func(t *testing.T, cfg RouterConfig) {
				if !cfg.TrustProxy {
					t.Errorf("expected TrustProxy true, got false")
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := parseOptions(tt.opts...)
			tt.validate(t, cfg)
		})
	}
}

func TestNewRouterWithDisabledRateLimit(t *testing.T) {
	defer goleak.VerifyNone(t)
	r := NewRouter(
		WithRateLimit(0, 0), // Disabled
		WithLogger(false),
	)
	if r == nil {
		t.Fatal("expected non-nil router")
	}
	r.Get("/test", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	// Multiple requests should all succeed.
	for i := 0; i < 10; i++ {
		req := httptest.NewRequest(http.MethodGet, "/test", nil)
		rr := httptest.NewRecorder()
		r.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("request %d: expected 200, got %d", i, rr.Code)
		}
	}
}

func TestNewRouterRateBurstZeroDefaultsToBurst(t *testing.T) {
	defer goleak.VerifyNone(t)
	// RateLimit > 0 but RateBurst <= 0 → burst defaults to int(RateLimit).
	r := NewRouter(
		WithRateLimit(10, 0),
		WithLogger(false),
	)
	if r == nil {
		t.Fatal("expected non-nil router")
	}
}

func TestNewRouterFractionalRateLimitAllowsRequest(t *testing.T) {
	defer goleak.VerifyNone(t)
	// Fractional RateLimit < 1 with burst <= 0 clamps burst to 1 so requests are not permanently blocked.
	r := NewRouter(
		WithRateLimit(0.5, 0),
		WithLogger(false),
	)
	r.Get("/test", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	rr := httptest.NewRecorder()
	r.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 for first request with fractional rate limit, got %d", rr.Code)
	}
}

func TestWithTrustProxy(t *testing.T) {
	defer goleak.VerifyNone(t)

	t.Run("default ignores proxy headers", func(t *testing.T) {
		r := NewRouter(WithLogger(false))
		var gotRemoteAddr string
		r.Get("/ip", func(w http.ResponseWriter, r *http.Request) {
			gotRemoteAddr = r.RemoteAddr
			w.WriteHeader(http.StatusOK)
		})

		req := httptest.NewRequest(http.MethodGet, "/ip", nil)
		req.RemoteAddr = "10.0.0.1:12345"
		req.Header.Set("X-Forwarded-For", "203.0.113.5")
		rr := httptest.NewRecorder()
		r.ServeHTTP(rr, req)

		if rr.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rr.Code)
		}
		if gotRemoteAddr != "10.0.0.1:12345" {
			t.Fatalf("expected RemoteAddr unchanged %q, got %q", "10.0.0.1:12345", gotRemoteAddr)
		}
	})

	t.Run("enabled trusts proxy headers", func(t *testing.T) {
		r := NewRouter(WithTrustProxy(true), WithLogger(false))
		var gotRemoteAddr string
		r.Get("/ip", func(w http.ResponseWriter, r *http.Request) {
			gotRemoteAddr = r.RemoteAddr
			w.WriteHeader(http.StatusOK)
		})

		req := httptest.NewRequest(http.MethodGet, "/ip", nil)
		req.RemoteAddr = "10.0.0.1:12345"
		req.Header.Set("X-Forwarded-For", "203.0.113.5")
		rr := httptest.NewRecorder()
		r.ServeHTTP(rr, req)

		if rr.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rr.Code)
		}
		if gotRemoteAddr != "203.0.113.5" {
			t.Fatalf("expected RemoteAddr %q from X-Forwarded-For, got %q", "203.0.113.5", gotRemoteAddr)
		}
	})
}

func TestNewServer_TableDriven(t *testing.T) {
	defer goleak.VerifyNone(t)
	tests := []struct {
		name string
		opts []RouterOption
	}{
		{"no options provided", nil},
		{"slice with nil options safety", []RouterOption{nil, WithReadTimeout(5 * time.Second), nil}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := NewRouter(WithLogger(false))
			srv := NewServer(":8080", r, tt.opts...)
			if srv.Addr != ":8080" {
				t.Fatalf("expected :8080, got %s", srv.Addr)
			}
		})
	}
}

func TestNewServer(t *testing.T) {
	defer goleak.VerifyNone(t)
	r := NewRouter(WithLogger(false))
	srv := NewServer(":8080", r, WithReadTimeout(5*time.Second), WithReadHeaderTimeout(2*time.Second), WithWriteTimeout(5*time.Second), WithIdleTimeout(10*time.Second))
	if srv.Addr != ":8080" {
		t.Fatalf("expected :8080, got %s", srv.Addr)
	}
	if srv.ReadTimeout != 5*time.Second {
		t.Fatalf("expected 5s read timeout, got %v", srv.ReadTimeout)
	}
	if srv.ReadHeaderTimeout != 2*time.Second {
		t.Fatalf("expected 2s read header timeout, got %v", srv.ReadHeaderTimeout)
	}
	if srv.WriteTimeout != 5*time.Second {
		t.Fatalf("expected 5s write timeout, got %v", srv.WriteTimeout)
	}
	if srv.IdleTimeout != 10*time.Second {
		t.Fatalf("expected 10s idle timeout, got %v", srv.IdleTimeout)
	}
}

func TestDefaultRouterConfig(t *testing.T) {
	defer goleak.VerifyNone(t)
	cfg := DefaultRouterConfig()
	if cfg.RateLimit != 100 {
		t.Fatalf("expected 100, got %f", cfg.RateLimit)
	}
	if cfg.RateBurst != 200 {
		t.Fatalf("expected 200, got %d", cfg.RateBurst)
	}
	if cfg.ReadTimeout != 15*time.Second {
		t.Fatalf("expected 15s, got %v", cfg.ReadTimeout)
	}
	if cfg.ReadHeaderTimeout != 5*time.Second {
		t.Fatalf("expected 5s read header timeout, got %v", cfg.ReadHeaderTimeout)
	}
	if cfg.WriteTimeout != 15*time.Second {
		t.Fatalf("expected 15s, got %v", cfg.WriteTimeout)
	}
	if cfg.IdleTimeout != 120*time.Second {
		t.Fatalf("expected 120s, got %v", cfg.IdleTimeout)
	}
	if !cfg.EnableLogger {
		t.Fatal("expected logger enabled by default")
	}
	if cfg.MetricsPath != "" {
		t.Fatalf("expected empty MetricsPath by default, got %q", cfg.MetricsPath)
	}
	if cfg.TrustProxy {
		t.Fatal("expected TrustProxy false by default")
	}
}

func TestGracefulShutdown_Signal(t *testing.T) {
	defer goleak.VerifyNone(t)
	if runtime.GOOS == "windows" {
		return
	}

	tests := []struct {
		name    string
		timeout time.Duration
	}{
		{
			name:    "With positive timeout",
			timeout: 5 * time.Second,
		},
		{
			name:    "With zero timeout",
			timeout: 0,
		},
		{
			name:    "With negative timeout",
			timeout: -1 * time.Second,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := &http.Server{
				Addr: "127.0.0.1:0", // Listen on any available port
				Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					time.Sleep(100 * time.Millisecond) // Simulate work
					w.WriteHeader(http.StatusOK)
				}),
				ReadHeaderTimeout: 5 * time.Second,
			}

			errCh := make(chan error, 1)
			go func() {
				errCh <- GracefulShutdown(srv, tt.timeout)
			}()

			// Give the server time to start
			time.Sleep(100 * time.Millisecond)

			// Send SIGINT
			p, err := os.FindProcess(os.Getpid())
			if err != nil {
				t.Fatalf("failed to find process: %v", err)
			}
			if err := p.Signal(syscall.SIGINT); err != nil {
				t.Fatalf("failed to send signal: %v", err)
			}

			// Wait for GracefulShutdown to return
			timer := time.NewTimer(2 * time.Second)
			defer timer.Stop()
			select {
			case err := <-errCh:
				if err != nil {
					t.Fatalf("expected nil error, got %v", err)
				}
			case <-timer.C:
				t.Fatal("timeout waiting for GracefulShutdown to return")
			}
		})
	}
}

func TestGracefulShutdown_ServerError(t *testing.T) {
	defer goleak.VerifyNone(t)
	// Start a dummy server to occupy a port
	dummy := &http.Server{Addr: "127.0.0.1:0", ReadHeaderTimeout: 5 * time.Second}
	ln, err := net.Listen("tcp", dummy.Addr)
	if err != nil {
		t.Fatalf("failed to listen: %v", err)
	}
	defer mustCloseRouterTest(t, ln)
	go func() {
		if serveErr := dummy.Serve(ln); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			t.Errorf("dummy server failed: %v", serveErr)
		}
	}()
	defer func() {
		_ = dummy.Shutdown(context.Background())
	}()

	// Try to start a server on the same address to cause an error
	srv := &http.Server{
		Addr:              ln.Addr().String(),
		Handler:           http.DefaultServeMux,
		ReadHeaderTimeout: 5 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		errCh <- GracefulShutdown(srv, 5*time.Second)
	}()

	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	select {
	case err := <-errCh:
		if err == nil {
			t.Fatal("expected error due to port already in use, got nil")
		}
	case <-timer.C:
		t.Fatal("timeout waiting for GracefulShutdown to return error")
	}
}

func TestGracefulShutdown_ServerClosed(t *testing.T) {
	defer goleak.VerifyNone(t)
	tests := []struct {
		name    string
		timeout time.Duration
		wantErr bool
	}{
		{
			name:    "Server natively closed returns ErrServerClosed handled as nil",
			timeout: 5 * time.Second,
			wantErr: false,
		},
		{
			name:    "Server natively closed with zero timeout",
			timeout: 0,
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := &http.Server{
				Addr:              "127.0.0.1:0",
				Handler:           http.DefaultServeMux,
				ReadHeaderTimeout: 5 * time.Second,
			}

			errCh := make(chan error, 1)
			go func() {
				errCh <- GracefulShutdown(srv, tt.timeout)
			}()

			time.Sleep(50 * time.Millisecond)

			if err := srv.Close(); err != nil {
				t.Fatalf("failed to close server: %v", err)
			}

			timer := time.NewTimer(2 * time.Second)
			defer timer.Stop()
			select {
			case err := <-errCh:
				if (err != nil) != tt.wantErr {
					t.Errorf("GracefulShutdown() error = %v, wantErr %v", err, tt.wantErr)
				}
			case <-timer.C:
				t.Fatal("timeout waiting for GracefulShutdown to handle ErrServerClosed")
			}
		})
	}
}

type mockRateLimiter struct {
	allowVal bool
}

func (m *mockRateLimiter) Allow() bool {
	return m.allowVal
}

func TestWithCustomRateLimiter(t *testing.T) {
	defer goleak.VerifyNone(t)
	mockLimiter := &mockRateLimiter{allowVal: true}
	r := NewRouter(WithCustomRateLimiter(mockLimiter))
	if r == nil {
		t.Fatal("expected router to not be nil")
	}

	r.Get("/test", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	// 1. Should succeed when Allow() is true
	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	rr := httptest.NewRecorder()
	r.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rr.Code)
	}

	// 2. Should block when Allow() is false
	mockLimiter.allowVal = false
	req = httptest.NewRequest(http.MethodGet, "/test", nil)
	rr = httptest.NewRecorder()
	r.ServeHTTP(rr, req)
	if rr.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429, got %d", rr.Code)
	}

	// 3. Should NOT bypass rate limiting for /metrics when MetricsPath is empty by default
	req = httptest.NewRequest(http.MethodGet, "/metrics", nil)
	rr = httptest.NewRecorder()
	r.ServeHTTP(rr, req)
	if rr.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 for /metrics when MetricsPath is disabled, got %d", rr.Code)
	}
}

func TestWithMetricsPath_BypassesRateLimit(t *testing.T) {
	defer goleak.VerifyNone(t)
	mockLimiter := &mockRateLimiter{allowVal: false}
	r := NewRouter(
		WithCustomRateLimiter(mockLimiter),
		WithMetricsPath("/internal/metrics"),
		WithLogger(false),
	)
	r.Get("/test", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	// Custom metrics path bypasses rate limit even when Allow() is false.
	req := httptest.NewRequest(http.MethodGet, "/internal/metrics", nil)
	rr := httptest.NewRecorder()
	r.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 for custom metrics path, got %d", rr.Code)
	}

	// Hardcoded /metrics is NOT bypassed.
	req = httptest.NewRequest(http.MethodGet, "/metrics", nil)
	rr = httptest.NewRecorder()
	r.ServeHTTP(rr, req)
	if rr.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 for /metrics when custom metrics path is set, got %d", rr.Code)
	}

	// Regular routes remain rate-limited.
	req = httptest.NewRequest(http.MethodGet, "/test", nil)
	rr = httptest.NewRecorder()
	r.ServeHTTP(rr, req)
	if rr.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 for /test, got %d", rr.Code)
	}
}

func TestRateLimitMiddleware_NilLimiter(t *testing.T) {
	defer goleak.VerifyNone(t)
	// Should not panic, should just pass through
	handler := RateLimitMiddleware(nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rr.Code)
	}
}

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
	if rr.Code != http.StatusOK {
		t.Fatalf("expected custom metrics path to return 200 without rate limiting, got %d", rr.Code)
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

func TestWithMetricsPath_NormalizesMissingLeadingSlash(t *testing.T) {
	defer goleak.VerifyNone(t)
	r := NewRouter(
		WithMetricsPath("internal/metrics"),
		WithRateLimit(1, 1),
	)

	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodGet, "/internal/metrics", nil)
		rr := httptest.NewRecorder()
		r.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("request %d: expected 200 OK for normalized metrics path, got %d", i+1, rr.Code)
		}
	}
}
