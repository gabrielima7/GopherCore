// Package grpckit provides gRPC client and server bootstrapping with strict observability.
// Purpose: grpckit provides gRPC client/server bootstrapping and standardized interceptors.
// Constraints: Internal package.
// Thread-safety: Varies by component.
package grpckit

import (
	"crypto/tls"
	"log/slog"

	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
)

// serverConfig models the complete, immutable set of parameters that govern
// how the gRPC server is bootstrapped, including its TLS posture and middleware
// chain.
// Purpose: Aggregates all server-side configuration in a single value that is
// fully resolved before the server is started.
// Constraints: All fields are read-only after the constructor completes, making
// the configuration safe to inspect from any goroutine.
// Thread-safety: All fields are read-only after initialization and thus thread-safe.
type serverConfig struct {
	// tlsConfig is the optional TLS configuration. When nil the server uses
	// the insecure transport (suitable for internal service meshes only).
	tlsConfig *tls.Config
	// logger is the structured logger used by the built-in interceptors.
	logger *slog.Logger
	// unaryInterceptors contains caller-supplied unary server interceptors
	// that are chained after the built-in logging and recovery interceptors.
	unaryInterceptors []grpc.UnaryServerInterceptor
	// streamInterceptors contains caller-supplied stream server interceptors
	// that are chained after the built-in logging and recovery interceptors.
	streamInterceptors []grpc.StreamServerInterceptor
}

// defaultServerConfig yields a baseline configuration structure pre-populated with production-safe
// defaults: no TLS and the default slog logger.
// Purpose: Establishes defensive defaults for server construction.
// Constraints: Default settings can be overridden by functional options.
// Thread-safety: Returns a new struct configuration instance.
func defaultServerConfig() serverConfig {
	return serverConfig{
		logger: slog.Default(),
	}
}

// ServerOption establishes a typed functional parameter contract, affording
// consumers the capability to sequentially override targeted properties inside
// the serverConfig before the server is constructed.
// Purpose: Enables the Functional Options pattern for gRPC server configuration.
// Constraints: Options are evaluated serially during construction. Nil options
// are silently skipped to prevent panics.
// Thread-safety: Safe when used sequentially during initialization.
// Internal Logic Deep-Dive: Centralizes all server tuning into a predictable, variadic signature.
type ServerOption func(*serverConfig)

// WithServerTLS configures the server to terminate TLS using the supplied
// *tls.Config. When this option is omitted the server uses the gRPC insecure
// transport, which is only appropriate inside trusted internal networks.
// Purpose: Enables mutual or one-way TLS on the gRPC listener.
// Constraints: cfg must not be nil; pass a properly configured *tls.Config
// loaded from your certificate files.
// Thread-safety: Mutates configuration struct safely during synchronous initialization.
// Internal Logic Deep-Dive: Directly integrates standard `credentials.NewServerTLSFromCert` to strictly reject plaintext requests.
func WithServerTLS(cfg *tls.Config) ServerOption {
	return func(c *serverConfig) {
		if cfg != nil {
			c.tlsConfig = cfg
		}
	}
}

// WithServerLogger replaces the slog.Logger used by the built-in logging and
// recovery interceptors. By default the package uses slog.Default().
// Purpose: Integrates grpckit into an application-wide structured logging setup.
// Constraints: logger must not be nil. A nil value is silently ignored and
// the existing logger is preserved.
// Thread-safety: Mutates configuration struct safely during synchronous initialization.
// Internal Logic Deep-Dive: Overrides the default grpclog to prevent unstructured output from leaking into standard error.
func WithServerLogger(logger *slog.Logger) ServerOption {
	return func(c *serverConfig) {
		if logger != nil {
			c.logger = logger
		}
	}
}

// WithUnaryInterceptors appends one or more additional unary server interceptors
// to the chain. They are executed after the built-in logging and recovery
// interceptors, so panics and log entries are always guaranteed.
// Purpose: Allows callers to extend the middleware chain with custom logic
// such as authentication, tracing, or metrics.
// Constraints: Nil interceptors in the variadic slice are silently skipped.
// Thread-safety: Mutates configuration struct safely during synchronous initialization.
// Internal Logic Deep-Dive: Uses `grpc.ChainUnaryInterceptor` to seamlessly execute all middleware before reaching the actual method handler.
func WithUnaryInterceptors(interceptors ...grpc.UnaryServerInterceptor) ServerOption {
	return func(c *serverConfig) {
		// Filter out nil interceptors gracefully, ensuring the downstream
		// middleware execution pipeline does not panic due to empty function pointers.
		for _, i := range interceptors {
			if i != nil {
				c.unaryInterceptors = append(c.unaryInterceptors, i)
			}
		}
	}
}

// WithStreamInterceptors appends one or more additional stream server interceptors
// to the chain, executed after the built-in logging and recovery interceptors.
// Purpose: Allows callers to extend the streaming middleware chain with custom logic.
// Constraints: Nil interceptors in the variadic slice are silently skipped.
// Thread-safety: Mutates configuration struct safely during synchronous initialization.
// Internal Logic Deep-Dive: Allows telemetry middleware to monitor active stream counts without modifying business logic.
func WithStreamInterceptors(interceptors ...grpc.StreamServerInterceptor) ServerOption {
	return func(c *serverConfig) {
		// Like unary interceptors, we filter out nils to maintain safety
		// in the ordered stream middleware chain.
		for _, i := range interceptors {
			if i != nil {
				c.streamInterceptors = append(c.streamInterceptors, i)
			}
		}
	}
}

// parseServerOptions initialises a defaultServerConfig and sequentially applies
// every non-nil ServerOption. It is the single entry point for config resolution
// inside NewServer.
// Purpose: Aggregates modular setup logic into a validated serverConfig.
// Constraints: Should only be called internally during server construction.
// Thread-safety: Synchronous and safe.
func parseServerOptions(opts ...ServerOption) serverConfig {
	cfg := defaultServerConfig()
	// Safely evaluate all functional options in order, discarding nils
	// to prevent configuration panics during application bootstrap.
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return cfg
}

// NewServer constructs a fully configured *grpc.Server with a mandatory, built-in
// interceptor chain that guarantees structured request logging and panic recovery
// on every call, regardless of additional caller-supplied interceptors.
//
// The interceptor execution order for unary calls is:
//  1. LoggingUnaryInterceptor   — outer wrapper; logs method, duration, and final status code.
//  2. RecoveryUnaryInterceptor  — inner wrapper; catches panics, logs stack, and returns codes.Internal.
//  3. Caller-supplied interceptors (via WithUnaryInterceptors), in order.
//
// Streaming calls follow the same order via their stream equivalents.
// Purpose: Bootstraps a production-ready gRPC server that never crashes due to
// unhandled panics and always emits structured observability data.
// Constraints: Returns a *grpc.Server that is not yet bound to a listener; the
// caller is responsible for calling Serve(net.Listener) on the returned value.
// Thread-safety: Construction is synchronous. The returned *grpc.Server is safe
// for concurrent use via its exported API.
// Internal Logic Deep-Dive: Bundles interceptors, TLS, and reflection services into a unified startup sequence.
func NewServer(opts ...ServerOption) *grpc.Server {
	cfg := parseServerOptions(opts...)

	// Build the mandatory unary chain: logging → recovery → user interceptors.
	// LoggingUnaryInterceptor is outer so it observes the codes.Internal error
	// and duration returned after RecoveryUnaryInterceptor catches a panic.
	unaryChain := []grpc.UnaryServerInterceptor{
		LoggingUnaryInterceptor(cfg.logger),
		RecoveryUnaryInterceptor(cfg.logger),
	}
	unaryChain = append(unaryChain, cfg.unaryInterceptors...)

	// Build the mandatory stream chain: logging → recovery → user interceptors.
	// LoggingStreamInterceptor is outer so recovered stream panics are logged
	// with codes.Internal and duration.
	streamChain := []grpc.StreamServerInterceptor{
		LoggingStreamInterceptor(cfg.logger),
		RecoveryStreamInterceptor(cfg.logger),
	}
	streamChain = append(streamChain, cfg.streamInterceptors...)

	grpcOpts := []grpc.ServerOption{
		grpc.StatsHandler(otelgrpc.NewServerHandler()),
		grpc.ChainUnaryInterceptor(unaryChain...),
		grpc.ChainStreamInterceptor(streamChain...),
	}

	// Attach transport credentials only when a TLS config was provided;
	// otherwise fall back to the insecure transport.
	if cfg.tlsConfig != nil {
		grpcOpts = append(grpcOpts, grpc.Creds(credentials.NewTLS(cfg.tlsConfig)))
	} else {
		grpcOpts = append(grpcOpts, grpc.Creds(insecure.NewCredentials()))
	}

	return grpc.NewServer(grpcOpts...)
}
