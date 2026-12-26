package auth

import (
	"net/http"
	"time"

	"github.com/NR3101/payments/internal/platform/authn"
	"github.com/NR3101/payments/internal/platform/httpx"
	"github.com/google/uuid"
)

// API request and response types for the authentication service.
type (
	credentials struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	refreshRequest struct {
		RefreshToken string `json:"refresh_token"`
	}
	userResponse struct {
		ID        uuid.UUID `json:"id"`
		Email     string    `json:"email"`
		CreatedAt time.Time `json:"created_at"`
	}
	tokenResponse struct {
		AccessToken  string `json:"access_token"`
		TokenType    string `json:"token_type"`
		ExpiresIn    int    `json:"expires_in"` // in seconds
		RefreshToken string `json:"refresh_token"`
	}
)

// toUserResponse converts a User to a userResponse. It extracts the ID, email, and creation timestamp from the User and returns a userResponse struct suitable for sending in API responses.
func toUserResponse(u User) userResponse {
	return userResponse{ID: u.ID, Email: u.Email, CreatedAt: u.CreatedAt}
}

// Handler is responsible for handling HTTP requests related to authentication.
type Handler struct {
	svc      *Service
	verifier *authn.Verifier
}

func NewHandler(svc *Service, verifier *authn.Verifier) *Handler {
	return &Handler{svc: svc, verifier: verifier}
}

// Register registers the authentication-related HTTP routes with the provided ServeMux. It sets up handlers for user registration, login, token refresh, logout, and retrieving the authenticated user's information. The /v1/auth/me route is protected by the JWT verifier middleware to ensure that only authenticated users can access it.
func (h *Handler) Register(mux *http.ServeMux) {
	mux.Handle("POST /v1/auth/register", httpx.HandlerFunc(h.registerUser))
	mux.Handle("POST /v1/auth/login", httpx.HandlerFunc(h.login))
	mux.Handle("POST /v1/auth/refresh", httpx.HandlerFunc(h.refresh))
	mux.Handle("POST /v1/auth/logout", httpx.HandlerFunc(h.logout))
	mux.Handle("GET /v1/auth/me", h.verifier.Require(httpx.HandlerFunc(h.me)))
	// Internal route for retrieving user information by ID. This route is intended for internal use by other services and is not exposed to external clients.
	mux.Handle("GET /internal/users/{id}", httpx.HandlerFunc(h.user))
}

// registerUser handles the user registration request. It decodes the incoming JSON request containing user credentials, calls the authentication service to register the user, and responds with the created user's information in JSON format.
func (h *Handler) registerUser(w http.ResponseWriter, r *http.Request) error {
	var req credentials
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	u, err := h.svc.Register(r.Context(), req.Email, req.Password)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusCreated, toUserResponse(u))
	return nil
}

// login handles the user login request. It decodes the incoming JSON request containing user credentials, calls the authentication service to authenticate the user and issue tokens, and responds with the issued tokens in JSON format.
func (h *Handler) login(w http.ResponseWriter, r *http.Request) error {
	var req credentials
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	t, err := h.svc.Login(r.Context(), req.Email, req.Password)
	if err != nil {
		return err
	}
	writeTokens(w, r, t)
	return nil
}

// refresh handles the token refresh request. It decodes the incoming JSON request containing a refresh token, calls the authentication service to refresh the tokens, and responds with the new set of tokens in JSON format. If the refresh token is invalid or expired, it returns an appropriate error response.
func (h *Handler) refresh(w http.ResponseWriter, r *http.Request) error {
	var req refreshRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	t, err := h.svc.Refresh(r.Context(), req.RefreshToken)
	if err != nil {
		return err
	}
	writeTokens(w, r, t)
	return nil
}

// logout handles the user logout request. It decodes the incoming JSON request containing a refresh token, calls the authentication service to invalidate the token, and responds with a 204 No Content status.
func (h *Handler) logout(w http.ResponseWriter, r *http.Request) error {
	var req refreshRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	if err := h.svc.Logout(r.Context(), req.RefreshToken); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// me retrieves the information of the currently authenticated user. It extracts the user ID from the request context, calls the authentication service to fetch the user's information, and responds with the user's information in JSON format.
func (h *Handler) me(w http.ResponseWriter, r *http.Request) error {
	id, _ := authn.UserID(r.Context())
	u, err := h.svc.User(r.Context(), id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, toUserResponse(u))
	return nil
}

// user retrieves the information of a user by their ID. It is used by our internal services only(like notification service).
func (h *Handler) user(w http.ResponseWriter, r *http.Request) error {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		return ErrUserNotFound
	}
	u, err := h.svc.User(r.Context(), id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, toUserResponse(u))
	return nil
}

// writeTokens writes the issued tokens to the HTTP response. It sets the Cache-Control header to "no-store" to prevent caching of sensitive token information and responds with a JSON object containing the access token, token type, expiration time in seconds, and refresh token.
func writeTokens(w http.ResponseWriter, r *http.Request, t Tokens) {
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, r, http.StatusOK, tokenResponse{
		AccessToken:  t.Access,
		TokenType:    "Bearer",
		ExpiresIn:    int(t.ExpiresIn.Seconds()),
		RefreshToken: t.Refresh,
	})
}
