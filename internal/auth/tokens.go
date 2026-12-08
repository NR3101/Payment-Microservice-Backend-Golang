package auth

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"os"
	"time"

	"github.com/NR3101/payments/internal/platform/authn"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

// Signer is responsible for issuing JWT tokens using a specific Ed25519 private key. It creates tokens with claims such as issuer, subject (user ID), audience, issued-at time, expiration time, and a unique token ID. The tokens are signed using the EdDSA algorithm and include a key ID in the header for verification purposes.
type Signer struct {
	key   ed25519.PrivateKey
	keyID string
	ttl   time.Duration
}

// NewSigner creates a new Signer instance with the provided Ed25519 private key and token time-to-live (TTL). It generates a key ID from the public key associated with the private key to facilitate token verification.
func NewSigner(key ed25519.PrivateKey, ttl time.Duration) *Signer {
	return &Signer{
		key:   key,
		keyID: authn.KeyID(key.Public().(ed25519.PublicKey)),
		ttl:   ttl,
	}
}

// PublicKey returns the public key associated with the Signer's private key.
func (s *Signer) PublicKey() ed25519.PublicKey {
	return s.key.Public().(ed25519.PublicKey)
}

// Issue generates a new JWT token for the specified user ID and current time. It creates claims including issuer, subject (user ID), audience, issued-at time, expiration time, and a unique token ID. The token is signed using the Signer's private key and the EdDSA algorithm, and the key ID is included in the token header for verification purposes. If successful, it returns the signed token string; otherwise, it returns an error.
func (s *Signer) Issue(userID uuid.UUID, now time.Time) (string, error) {
	claims := jwt.RegisteredClaims{
		Issuer:   authn.Issuer,
		Subject:  userID.String(),
		Audience: jwt.ClaimStrings{authn.Audience},
		IssuedAt: jwt.NewNumericDate(now),
		ExpiresAt: jwt.NewNumericDate(
			now.Add(s.ttl),
		),
		ID: uuid.NewString(),
	}
	token := jwt.NewWithClaims(jwt.SigningMethodEdDSA, claims)
	token.Header["kid"] = s.keyID

	signed, err := token.SignedString(s.key)
	if err != nil {
		return "", fmt.Errorf("sign access token: %w", err)
	}
	return signed, nil
}

// ReadPrivateKey reads an Ed25519 private key from the specified PEM-encoded file. It decodes the PEM block, parses the PKCS#8 private key, and returns the Ed25519 private key. If the file cannot be read, the PEM block is invalid, or the key is not an Ed25519 private key, it returns an error.
func ReadPrivateKey(path string) (ed25519.PrivateKey, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(data)
	if block == nil || block.Type != "PRIVATE KEY" {
		return nil, fmt.Errorf("%s: no PEM private key", path)
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	ed, ok := key.(ed25519.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("%s: a %T, not an Ed25519 private key", path, key)
	}
	return ed, nil
}

// newRefreshToken generates a new random refresh token. It creates a 32-byte random byte slice, encodes it in base64 URL format without padding, and returns the resulting string. This token can be used for refreshing access tokens in an authentication system.
func newRefreshToken() string {
	b := make([]byte, 32)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// hashToken computes the SHA-256 hash of the provided token string and returns the resulting byte slice. No need to use a slow password hashing algorithm for refresh tokens since they are not user-facing and are stored securely in the database.
func hashToken(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}
