package grpcx

import (
	"context"
	"log/slog"
	"runtime/debug"
	"time"

	"github.com/NR3101/payments/internal/platform/httpx"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

const requestIDKey = "x-request-id"

func NewServer(logger *slog.Logger, interceptors ...grpc.UnaryServerInterceptor) *grpc.Server {
	chain := append([]grpc.UnaryServerInterceptor{
		RequestID, Log(logger), Recover(logger), Errors,
	}, interceptors...)
	return grpc.NewServer(grpc.ChainUnaryInterceptor(chain...))
}

// RequestID is a gRPC interceptor that ensures each request has a unique request ID. It checks for an existing request ID in the incoming metadata, validates it, and if it's not valid or missing, generates a new one. The request ID is then added to the context and sent back in the response headers for tracking purposes.
func RequestID(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
	var sent string
	if v := metadata.ValueFromIncomingContext(ctx, requestIDKey); len(v) > 0 {
		sent = v[0]
	}
	ctx, id := httpx.WithRequestID(ctx, sent)
	grpc.SetHeader(ctx, metadata.Pairs(requestIDKey, id))
	return handler(ctx, req)
}

// Log is a gRPC interceptor that logs the details of each request, including the method name, status code, and duration. It uses the provided logger to log the information at an appropriate log level based on the status code.
func Log(logger *slog.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		start := time.Now()
		resp, err := handler(ctx, req)
		code := status.Code(err)
		level := slog.LevelInfo
		if code == codes.Internal || code == codes.Unknown {
			level = slog.LevelError
		}
		logger.LogAttrs(ctx, level, "rpc",
			slog.String("method", info.FullMethod),
			slog.String("code", code.String()),
			slog.Duration("duration", time.Since(start)),
		)
		return resp, err
	}
}

// Recover is a gRPC interceptor that recovers from panics during request handling. Since grpc doesn't recover from panics, without this interceptor, a panic would crash the server. This interceptor ensures that if a panic occurs, it logs the panic details and stack trace using the provided logger, and returns an internal error status to the client.
func Recover(logger *slog.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (resp any, err error) {
		defer func() {
			if r := recover(); r != nil {
				logger.ErrorContext(ctx, "panic recovered",
					"method", info.FullMethod,
					"panic", r,
					"stack", string(debug.Stack()),
				)
				err = status.Error(codes.Internal, "internal error")
			}
		}()
		return handler(ctx, req)
	}
}

// Errors is a gRPC interceptor that converts errors returned by the handler into gRPC status codes. It uses the ToStatus function to convert the error into a gRPC status.Status object, which contains the appropriate gRPC status code and any additional details about the error. If the error is an internal error, it logs the error using slog.ErrorContext.
func Errors(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
	resp, err := handler(ctx, req)
	if err == nil {
		return resp, nil
	}
	s := ToStatus(err)
	if s.Code() == codes.Internal {
		slog.ErrorContext(ctx, "rpc failed", "err", err)
	}
	return resp, s.Err()
}

// Shutdown gracefully shuts down the gRPC server. It first attempts to gracefully stop the server, allowing any ongoing requests to complete. If the graceful stop does not complete within the context's deadline, it forcefully stops the server. This ensures that the server can be shut down cleanly without abruptly terminating active connections.
func Shutdown(ctx context.Context, s *grpc.Server) {
	done := make(chan struct{})
	go func() {
		s.GracefulStop()
		close(done)
	}()

	select {
	case <-done:
	case <-ctx.Done():
		s.Stop()
	}
}

// PropagateRequestID is a client interceptor that sends the request ID in ctx along with every RPC, so one ID follows a request across services.
func PropagateRequestID(
	ctx context.Context, method string, req, reply any,
	cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption,
) error {
	if id := httpx.RequestIDFrom(ctx); id != "" {
		ctx = metadata.AppendToOutgoingContext(ctx, requestIDKey, id)
	}
	return invoker(ctx, method, req, reply, cc, opts...)
}
