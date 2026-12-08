package auth

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"net/mail"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/NR3101/payments/internal/auth/authdb"
	"github.com/NR3101/payments/internal/platform/apperr"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	// ErrEmailTaken is returned when a user tries to register with an email that is already taken.
	ErrEmailTaken = fmt.Errorf("%w: email already taken", apperr.ErrConflict)
	// ErrInvalidCredentials is returned when a user provides invalid email or password during login.
	ErrInvalidCredentials = fmt.Errorf("%w: invalid email or password", apperr.ErrUnauthenticated)
	// ErrInvalidRefreshToken is returned when a user provides an invalid or expired refresh token during token refresh.
	ErrInvalidRefreshToken = fmt.Errorf("%w: invalid refresh token", apperr.ErrUnauthenticated)
	// ErrUserNotFound is returned when a user is not found in the database.
	ErrUserNotFound = fmt.Errorf("user: %w", apperr.ErrNotFound)
)

// User represents a user in the authentication system. It contains the user's unique ID, email address, and the timestamp when the user was created.
type User struct {
	ID        uuid.UUID
	Email     string
	CreatedAt time.Time
}

// toUser converts an authdb.User to a User. It extracts the ID, email, and creation timestamp from the database user and returns a User struct suitable for use in the authentication service.
func toUser(u authdb.User) User {
	return User{ID: u.ID, Email: u.Email, CreatedAt: u.CreatedAt}
}

// Tokens represents a set of authentication tokens issued to a user. It includes an access token, the duration until the access token expires, and a refresh token that can be used to obtain new access tokens without requiring the user to re-authenticate.
type Tokens struct {
	Access    string
	ExpiresIn time.Duration
	Refresh   string
}

// Service provides authentication services, including user registration, login, and token issuance.
type Service struct {
	pool       *pgxpool.Pool
	q          *authdb.Queries
	signer     *Signer
	refreshTTL time.Duration
	dummyHash  string
}

// NewService creates a new instance of the Service struct. It initializes the service with a database connection pool, an authdb.Queries instance for database operations, a Signer for issuing JWT tokens, and a refresh token time-to-live (TTL). It also generates a dummy password hash to mitigate timing attacks during login attempts with invalid credentials.
func NewService(pool *pgxpool.Pool, signer *Signer, refreshTTL time.Duration) *Service {
	dummy, _ := HashPassword(context.Background(), rand.Text())
	return &Service{
		pool:       pool,
		q:          authdb.New(pool),
		signer:     signer,
		refreshTTL: refreshTTL,
		dummyHash:  dummy,
	}
}

// Register registers a new user with the provided email and password. It validates the email format and length, hashes the password using Argon2id, and stores the user in the database. If the email is already taken, it returns an ErrEmailTaken error. If successful, it returns the newly created User struct.
func (s *Service) Register(ctx context.Context, email, password string) (User, error) {
	email = strings.TrimSpace(email)
	var v apperr.ValidationError
	if addr, err := mail.ParseAddress(email); err != nil || addr.Address != email || len(email) > 254 {
		v.Add("email", "must be a valid email address like user@example.com")
	}
	if n := utf8.RuneCountInString(password); n < 12 || n > 128 {
		v.Add("password", "must be between 12 and 128 characters long")
	}
	if err := v.Err(); err != nil {
		return User{}, err
	}

	hash, err := HashPassword(ctx, password)
	if err != nil {
		return User{}, err
	}
	u, err := s.q.CreateUser(ctx, authdb.CreateUserParams{Email: email, PasswordHash: hash})
	if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok && pgErr.Code == "23505" {
		return User{}, ErrEmailTaken
	}
	if err != nil {
		return User{}, fmt.Errorf("create user: %w", err)
	}
	return toUser(u), nil
}

// Login authenticates a user with the provided email and password. It retrieves the user from the database by email, verifies the password, and issues a new set of authentication tokens if the credentials are valid. If the email is not found or the password is incorrect, it returns an ErrInvalidCredentials error.
func (s *Service) Login(ctx context.Context, email, password string) (Tokens, error) {
	u, err := s.q.GetUserByEmail(ctx, strings.TrimSpace(email))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			// hash the password anyway to mitigate timing attacks and prevent user enumeration against a dummy hash.
			VerifyPassword(ctx, password, s.dummyHash)
			return Tokens{}, ErrInvalidCredentials
		}
		return Tokens{}, fmt.Errorf("get user: %w", err)
	}
	ok, err := VerifyPassword(ctx, password, u.PasswordHash)
	if err != nil {
		return Tokens{}, err
	}
	if !ok {
		return Tokens{}, ErrInvalidCredentials
	}
	return s.issue(ctx, s.q, u.ID, uuid.New(), nil)
}

// issue generates a new set of authentication tokens for the specified user ID and token family. It creates an access token using the Signer, generates a new refresh token, and stores the refresh token in the database with its associated user ID, family ID, parent ID (if any), and expiration time. If successful, it returns a Tokens struct containing the access token, its expiration duration, and the refresh token. If any error occurs during token issuance or storage, it returns an error.
func (s *Service) issue(
	ctx context.Context, q *authdb.Queries, userID, family uuid.UUID, parent *uuid.UUID) (Tokens, error) {
	now := time.Now()
	access, err := s.signer.Issue(userID, now)
	if err != nil {
		return Tokens{}, err
	}
	refresh := newRefreshToken()
	err = q.CreateRefreshToken(ctx, authdb.CreateRefreshTokenParams{
		UserID:    userID,
		TokenHash: hashToken(refresh),
		FamilyID:  family,
		ParentID:  parent,
		ExpiresAt: now.Add(s.refreshTTL),
	})
	if err != nil {
		return Tokens{}, fmt.Errorf("store refresh token: %w", err)
	}
	return Tokens{
		Access:    access,
		ExpiresIn: s.signer.ttl,
		Refresh:   refresh,
	}, nil
}

// Refresh refreshes the authentication tokens using the provided refresh token. It begins a database transaction, retrieves the refresh token for update, checks its validity (not revoked or expired), and rotates it if valid. If the token is invalid or has been reused, it revokes the entire token family and returns an ErrInvalidRefreshToken error. If successful, it issues a new set of tokens and commits the transaction. If any error occurs during the process, it rolls back the transaction and returns an appropriate error.
func (s *Service) Refresh(ctx context.Context, token string) (Tokens, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Tokens{}, fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback(ctx)
	q := s.q.WithTx(tx)

	old, err := q.GetRefreshTokenForUpdate(ctx, hashToken(token))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Tokens{}, ErrInvalidRefreshToken
		}
		return Tokens{}, fmt.Errorf("get refresh token: %w", err)
	}

	switch {
	case old.RevokedAt.Valid || !old.ExpiresAt.After(time.Now()):
		return Tokens{}, ErrInvalidRefreshToken
	case old.RotatedAt.Valid:
		n, err := q.RevokeFamily(ctx, old.FamilyID)
		if err != nil {
			return Tokens{}, fmt.Errorf("revoke family: %w", err)
		}
		if err := tx.Commit(ctx); err != nil {
			return Tokens{}, fmt.Errorf("commit: %w", err)
		}
		slog.WarnContext(ctx, "old refresh token reused, family revoked", "user_id", old.UserID, "family_id", old.FamilyID, "revoked_count", n)
		return Tokens{}, ErrInvalidRefreshToken
	}

	if err := q.RotateRefreshToken(ctx, old.ID); err != nil {
		return Tokens{}, fmt.Errorf("rotate refresh token: %w", err)
	}
	tokens, err := s.issue(ctx, q, old.UserID, old.FamilyID, &old.ID)
	if err != nil {
		return Tokens{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Tokens{}, fmt.Errorf("commit: %w", err)
	}
	return tokens, nil
}

// Logout revokes the entire family of refresh tokens associated with the provided refresh token. An unknown token is not an error, as the user may have already logged out or the token may have been revoked. Access tokens already issued are not revoked, but they will eventually expire.
func (s *Service) Logout(ctx context.Context, token string) error {
	if _, err := s.q.RevokeFamilyOf(ctx, hashToken(token)); err != nil {
		return fmt.Errorf("revoke family of: %w", err)
	}
	return nil
}

func (s *Service) User(ctx context.Context, id uuid.UUID) (User, error) {
	u, err := s.q.GetUser(ctx, id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return User{}, ErrUserNotFound
		}
		return User{}, fmt.Errorf("get user: %w", err)
	}
	return toUser(u), nil
}
