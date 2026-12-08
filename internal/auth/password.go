package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"runtime"
	"strings"

	"golang.org/x/crypto/argon2"
)

// Params holds the parameters for Argon2id password hashing.
type Params struct {
	Memory  uint32
	Time    uint32
	Threads uint8
}

// DefaultParams are the default parameters for Argon2id password hashing.
var DefaultParams = Params{Memory: 64 * 1024, Time: 3, Threads: 4}

const (
	// saltLen is the length of the random salt used for hashing.
	saltLen = 16
	// keyLen is the length of the derived key used for hashing.
	keyLen = 32
)

// errMalformedHash is returned when a password hash is malformed.
var errMalformedHash = errors.New("malformed password hash")

// hashSlots is a channel used to limit the number of concurrent password hashing operations to the number of available CPU cores. This helps prevent excessive CPU usage during password hashing, which can be computationally expensive.
var hashSlots = make(chan struct{}, runtime.GOMAXPROCS(0))

// b64 is a base64 encoding scheme that uses raw, unpadded encoding. It is used for encoding the salt and derived key in the password hash.
var b64 = base64.RawStdEncoding

// HashPassword hashes the given password using Argon2id and returns the encoded hash string. It generates a random salt, derives a key from the password and salt using the specified parameters, and formats the result into a string that includes the algorithm, version, parameters, salt, and derived key.
func HashPassword(ctx context.Context, password string) (string, error) {
	salt := make([]byte, saltLen)
	rand.Read(salt)
	p := DefaultParams
	key, err := derive(ctx, password, salt, p, keyLen)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, p.Memory, p.Time, p.Threads, b64.EncodeToString(salt), b64.EncodeToString(key)), nil
}

// VerifyPassword verifies the given password against the encoded hash string. It decodes the hash to extract the parameters, salt, and derived key, then derives a key from the provided password and salt using the same parameters. Finally, it compares the derived key with the stored key in constant time to prevent timing attacks.
func VerifyPassword(ctx context.Context, password, encoded string) (bool, error) {
	p, salt, key, err := decodeHash(encoded)
	if err != nil {
		return false, err
	}
	other, err := derive(ctx, password, salt, p, uint32(len(key)))
	if err != nil {
		return false, err
	}
	return subtle.ConstantTimeCompare(key, other) == 1, nil
}

// derive derives a key from the given password and salt using the specified parameters. It uses a channel to limit the number of concurrent hashing operations to prevent excessive CPU usage. If the context is canceled before the operation can proceed, it returns an error.
func derive(ctx context.Context, password string, salt []byte, p Params, n uint32) ([]byte, error) {
	select {
	case hashSlots <- struct{}{}:
		defer func() { <-hashSlots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return argon2.IDKey([]byte(password), salt, p.Time, p.Memory, p.Threads, n), nil
}

// decodeHash decodes the encoded hash string into its components: parameters, salt, and derived key. It checks the format of the encoded string and returns an error if it is malformed. The function splits the encoded string into parts, extracts the parameters, decodes the salt and key from base64, and returns them along with any error encountered during the process.
func decodeHash(encoded string) (p Params, salt []byte, key []byte, err error) {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" || parts[2] != fmt.Sprintf("v=%d", argon2.Version) {
		return p, nil, nil, errMalformedHash
	}
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &p.Memory, &p.Time, &p.Threads); err != nil {
		return p, nil, nil, errMalformedHash
	}
	salt, err = b64.DecodeString(parts[4])
	if err != nil {
		return p, nil, nil, errMalformedHash
	}
	key, err = b64.DecodeString(parts[5])
	if err != nil || len(key) == 0 {
		return p, nil, nil, errMalformedHash
	}
	return p, salt, key, nil
}
