package authn

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/NR3101/payments/internal/platform/apperr"
	"github.com/NR3101/payments/internal/platform/httpx"
	"github.com/NR3101/payments/internal/platform/logging"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

const (
	// Issuer is the expected issuer claim in the JWT token.
	Issuer = "payments-auth"
	// Audience is the expected audience claim in the JWT token.
	Audience = "payments-api"
)

var (
	// ErrMissingToken is returned when the Authorization header is missing or does not contain a Bearer token.
	ErrMissingToken = fmt.Errorf("%w: missing bearer token", apperr.ErrUnauthenticated)
	// ErrInvalidToken is returned when the provided token is invalid or expired.
	ErrInvalidToken = fmt.Errorf("%w: invalid or expired access token", apperr.ErrUnauthenticated)
)

// KeyID generates a unique key ID for the given Ed25519 public key. It computes the SHA-256 hash of the key and returns the first 8 bytes of the hash encoded in base64 URL format. This key ID is used to identify the public key when verifying JWT tokens.
func KeyID(key ed25519.PublicKey) string {
	sum := sha256.Sum256(key)
	return base64.RawURLEncoding.EncodeToString(sum[:8])
}

// Verifier is responsible for verifying JWT tokens using a specific Ed25519 public key. It checks the token's signature, issuer, audience, expiration, and other claims to ensure the token is valid and has not been tampered with.
type Verifier struct {
	key    ed25519.PublicKey
	keyID  string
	parser *jwt.Parser
}

// NewVerifier creates a new Verifier instance with the provided Ed25519 public key. It initializes a JWT parser with specific validation options, including allowed signing methods, expected issuer and audience, and required claims such as expiration and issued-at times. The key ID is generated from the public key to facilitate token verification.
func NewVerifier(key ed25519.PublicKey) *Verifier {
	return &Verifier{
		key:   key,
		keyID: KeyID(key),
		parser: jwt.NewParser(
			jwt.WithValidMethods([]string{jwt.SigningMethodEdDSA.Alg()}),
			jwt.WithIssuer(Issuer),
			jwt.WithAudience(Audience),
			jwt.WithExpirationRequired(),
			jwt.WithIssuedAt(),
			jwt.WithLeeway(30*time.Second), // Allow a 30-second leeway bcz of potential clock skew b/w multiple servers.
		),
	}
}

// Verify verifies the provided JWT token string. It parses the token, checks the signature using the stored public key, and validates the claims such as issuer, audience, expiration, and issued-at times. If the token is valid, it extracts and returns the user ID from the subject claim. If the token is invalid or expired, it returns an appropriate error.
func (v *Verifier) Verify(token string) (uuid.UUID, error) {
	var claims jwt.RegisteredClaims
	_, err := v.parser.ParseWithClaims(token, &claims, func(t *jwt.Token) (any, error) {
		if kid, _ := t.Header["kid"].(string); kid != v.keyID {
			return nil, fmt.Errorf("unknown key ID: %q", kid)
		}
		return v.key, nil
	})
	if err != nil {
		return uuid.Nil, fmt.Errorf("%w: %w", ErrInvalidToken, err)
	}
	id, err := uuid.Parse(claims.Subject)
	if err != nil {
		return uuid.Nil, fmt.Errorf("%w: subject %q is not a valid user ID", ErrInvalidToken, claims.Subject)
	}
	return id, nil
}

// userIDKey is a context key used to store the user ID in the request context. It is used to retrieve the authenticated user's ID after successful token verification.
type userIDKey struct{}

// Require is a middleware that enforces authentication by verifying the presence and validity of a Bearer token in the Authorization header. It extracts the token, verifies it using the Verifier, and if valid, adds the user ID to the request context. If the token is missing or invalid, it responds with an appropriate error and sets the WWW-Authenticate header to indicate that authentication is required.
func (v *Verifier) Require(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := bearer(r.Header.Get("Authorization"))
		if token == "" {
			w.Header().Set("WWW-Authenticate", "Bearer")
			httpx.Error(w, r, ErrMissingToken)
			return
		}
		id, err := v.Verify(token)
		if err != nil {
			slog.InfoContext(r.Context(), "access token refused", "err", err)
			w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
			httpx.Error(w, r, ErrInvalidToken)
			return
		}
		next.ServeHTTP(w, r.WithContext(withUser(r.Context(), id)))
	})
}

// bearer extracts the Bearer token from the Authorization header. It checks if the header starts with "Bearer " (case-insensitive) and returns the token part. If the header does not contain a valid Bearer token, it returns an empty string.
func bearer(token string) string {
	scheme, token, _ := strings.Cut(token, " ")
	if !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return token
}

// withUser adds the authenticated user's ID to the request context. It creates a new context with the user ID and also adds a logging attribute for the user ID, allowing it to be included in log entries for better traceability of requests associated with a specific user.
func withUser(ctx context.Context, id uuid.UUID) context.Context {
	ctx = context.WithValue(ctx, userIDKey{}, id)
	return logging.With(ctx, slog.String("user_id", id.String()))
}

// UserID retrieves the authenticated user's ID from the request context. It returns the user ID and a boolean indicating whether the user ID was found in the context. If the user ID is not present, it returns uuid.Nil and false.
func UserID(ctx context.Context) (uuid.UUID, bool) {
	id, ok := ctx.Value(userIDKey{}).(uuid.UUID)
	return id, ok
}

// ReadPublicKey reads an Ed25519 public key from a PEM-encoded file at the specified path. It decodes the PEM block, parses the public key, and returns it. If the file does not contain a valid public key or if any error occurs during reading or parsing, it returns an appropriate error.
func ReadPublicKey(path string) (ed25519.PublicKey, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(data)
	if block == nil || block.Type != "PUBLIC KEY" {
		return nil, fmt.Errorf("%s: no public key", path)
	}
	key, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	ed, ok := key.(ed25519.PublicKey)
	if !ok {
		return nil, fmt.Errorf("%s: a %T is not an Ed25519 public key", path, key)
	}
	return ed, nil
}
