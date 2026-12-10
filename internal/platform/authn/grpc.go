package authn

import (
	"context"
	"log/slog"
	"slices"
	"strings"

	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
)

// UnaryInterceptor returns a gRPC unary server interceptor that verifies JWT tokens for incoming requests. It checks the Authorization header for a Bearer token, verifies it using the Verifier, and adds the user ID to the context if the token is valid. If the service is listed as public, it bypasses authentication.
func (v *Verifier) UnaryInterceptor(public ...string) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		// FullMethod looks like /package.service/method i.e. /wallet.v1.WalletService/GetBalance
		service, _, _ := strings.Cut(strings.TrimPrefix(info.FullMethod, "/"), "/")
		if slices.Contains(public, service) {
			return handler(ctx, req) // Skip authentication for public services
		}
		values := metadata.ValueFromIncomingContext(ctx, "authorization")
		if len(values) != 1 || bearer(values[0]) == "" {
			return nil, ErrMissingToken
		}
		id, err := v.Verify(bearer(values[0]))
		if err != nil {
			slog.InfoContext(ctx, "access token refused", "err", err)
			return nil, ErrInvalidToken
		}
		return handler(withUser(ctx, id), req)
	}
}

// WithToken adds a Bearer token to the outgoing gRPC context. It appends the Authorization header with the provided token, allowing the client to authenticate requests to the server.
func WithToken(ctx context.Context, token string) context.Context {
	return metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+token)
}
