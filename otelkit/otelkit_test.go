package otelkit

import (
	"context"
	"errors"
	"go.uber.org/goleak"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/exporters/prometheus"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"
)

func TestInitSDK(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("google.golang.org/grpc/internal/grpcsync.(*CallbackSerializer).run"), goleak.IgnoreTopFunction("go.opentelemetry.io/otel/sdk/trace.(*batchSpanProcessor).processQueue"))
	tests := []struct {
		name        string
		serviceName string
		setupCtx    func() context.Context
		setupMock   func()
		wantErr     bool
		verify      func(t *testing.T, ctx context.Context, shutdown func(context.Context) error)
	}{
		{
			name:        "HappyPath_Success",
			serviceName: "test-service",
			setupCtx: func() context.Context {
				return context.Background()
			},
			wantErr: false,
			verify: func(t *testing.T, ctx context.Context, shutdown func(context.Context) error) {
				if shutdown == nil {
					t.Fatal("expected non-nil shutdown function")
				}

				// Verify global propagators were set.
				prop := otel.GetTextMapPropagator()
				if prop == nil {
					t.Fatal("expected global text map propagator to be set")
				}

				// Verify shutdown doesn't panic and behaves correctly
				shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				if shutdownErr := shutdown(shutdownCtx); shutdownErr != nil {
					t.Errorf("shutdown() returned error: %v", shutdownErr)
				}
			},
		},
		{
			name:        "UnhappyPath_ContextCanceled",
			serviceName: "test-service-canceled",
			setupCtx: func() context.Context {
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				return ctx
			},
			wantErr: true,
		},
		{
			name:        "UnhappyPath_CanceledContextShutdown",
			serviceName: "test-service-shutdown-fail",
			setupCtx: func() context.Context {
				return context.Background()
			},
			wantErr: false,
			verify: func(t *testing.T, ctx context.Context, shutdown func(context.Context) error) {
				if shutdown == nil {
					t.Fatal("expected non-nil shutdown function")
				}

				cancelCtx, cancel := context.WithCancel(context.Background())
				cancel()

				err := shutdown(cancelCtx)
				if err == nil {
					t.Error("expected error from shutdown with canceled context, got nil")
				}
			},
		},
		{
			name:        "UnhappyPath_ResourceMergeError",
			serviceName: "test-service-resource-error",
			setupCtx: func() context.Context {
				return context.Background()
			},
			setupMock: func() {
				resourceMerge = func(r1, r2 *resource.Resource) (*resource.Resource, error) {
					return nil, errors.New("simulated resource merge error")
				}
			},
			wantErr: true,
		},
		{
			name:        "UnhappyPath_TraceExporterError",
			serviceName: "test-service-trace-error",
			setupCtx: func() context.Context {
				return context.Background()
			},
			setupMock: func() {
				newTraceExporter = func(ctx context.Context, opts ...otlptracegrpc.Option) (*otlptrace.Exporter, error) {
					return nil, errors.New("simulated trace exporter error")
				}
			},
			wantErr: true,
		},
		{
			name:        "UnhappyPath_MetricExporterError",
			serviceName: "test-service-metric-error",
			setupCtx: func() context.Context {
				return context.Background()
			},
			setupMock: func() {
				newMetricExporter = func(opts ...prometheus.Option) (*prometheus.Exporter, error) {
					return nil, errors.New("simulated metric exporter error")
				}
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			origMerge := resourceMerge
			origTraceExporter := newTraceExporter
			origMetricExporter := newMetricExporter
			defer func() {
				resourceMerge = origMerge
				newTraceExporter = origTraceExporter
				newMetricExporter = origMetricExporter
			}()

			if tt.setupMock != nil {
				tt.setupMock()
			}

			ctx := tt.setupCtx()

			shutdown, err := InitSDK(ctx, tt.serviceName)

			if (err != nil) != tt.wantErr {
				t.Errorf("InitSDK() error = %v, wantErr %v", err, tt.wantErr)
				return
			}

			if err == nil && tt.verify != nil {
				tt.verify(t, ctx, shutdown)
			}
		})
	}
}

func TestInitSDK_MetricExporterErrorPreservesGlobalTracerProvider(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("google.golang.org/grpc/internal/grpcsync.(*CallbackSerializer).run"), goleak.IgnoreTopFunction("go.opentelemetry.io/otel/sdk/trace.(*batchSpanProcessor).processQueue"))

	origMetricExporter := newMetricExporter
	defer func() { newMetricExporter = origMetricExporter }()

	prevTP := otel.GetTracerProvider()
	sentinelTP := sdktrace.NewTracerProvider()
	otel.SetTracerProvider(sentinelTP)
	defer func() {
		otel.SetTracerProvider(prevTP)
		_ = sentinelTP.Shutdown(context.Background())
	}()

	newMetricExporter = func(opts ...prometheus.Option) (*prometheus.Exporter, error) {
		return nil, errors.New("simulated metric exporter error")
	}

	shutdown, err := InitSDK(context.Background(), "test-service-metric-fail")
	if err == nil {
		t.Fatal("expected error from InitSDK when metric exporter fails, got nil")
	}
	if shutdown != nil {
		t.Fatal("expected nil shutdown function on error")
	}
	if got := otel.GetTracerProvider(); got != sentinelTP {
		t.Fatalf("expected global TracerProvider to remain unchanged on metric exporter failure")
	}
}

func TestInitSDK_EmptyServiceNamePreservesDefault(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("google.golang.org/grpc/internal/grpcsync.(*CallbackSerializer).run"), goleak.IgnoreTopFunction("go.opentelemetry.io/otel/sdk/trace.(*batchSpanProcessor).processQueue"))

	prevTP := otel.GetTracerProvider()
	prevMP := otel.GetMeterProvider()
	prevProp := otel.GetTextMapPropagator()
	defer func() {
		otel.SetTracerProvider(prevTP)
		otel.SetMeterProvider(prevMP)
		otel.SetTextMapPropagator(prevProp)
	}()

	wantVal, wantFound := resource.Default().Set().Value(semconv.ServiceNameKey)
	if !wantFound || wantVal.AsString() == "" {
		t.Fatalf("expected non-empty default service.name, got found=%v val=%q", wantFound, wantVal.AsString())
	}

	shutdown, err := InitSDK(context.Background(), "")
	if err != nil {
		t.Fatalf("InitSDK() unexpected error: %v", err)
	}

	_, span := otel.GetTracerProvider().Tracer("test").Start(context.Background(), "op")
	defer span.End()
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = shutdown(shutdownCtx)
	}()

	ro, ok := span.(sdktrace.ReadOnlySpan)
	if !ok {
		t.Fatalf("expected sdktrace.ReadOnlySpan, got %T", span)
	}
	val, found := ro.Resource().Set().Value(semconv.ServiceNameKey)
	if !found || val.AsString() != wantVal.AsString() {
		t.Fatalf("expected service.name %q, got found=%v val=%q", wantVal.AsString(), found, val.AsString())
	}
}
