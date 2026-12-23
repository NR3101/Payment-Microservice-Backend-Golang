package transfer

import (
	"net/http"
	"regexp"

	"github.com/NR3101/payments/internal/platform/apperr"
	"github.com/NR3101/payments/internal/platform/authn"
	"github.com/NR3101/payments/internal/platform/httpx"
	"github.com/NR3101/payments/internal/platform/idempotency"
	"github.com/google/uuid"
)

// Handler serves the transfer API. It's asynchronous: a new transfer gets a 202 Accepted response immediately, and a URL to track its progress.
type Handler struct {
	Store *Store
	wake  func()
}

func NewHandler(store *Store, wake func()) *Handler {
	return &Handler{Store: store, wake: wake}
}

func (h *Handler) Register(mux *http.ServeMux) {
	mux.Handle("POST /v1/transfers", httpx.HandlerFunc(h.create))
	mux.Handle("GET /v1/transfers/{id}", httpx.HandlerFunc(h.get))
}

var currencyCode = regexp.MustCompile("^[A-Z]{3}$")

// create creates a new transfer and returns a 202 Accepted response with a Location header pointing to the transfer's URL.
func (h *Handler) create(w http.ResponseWriter, r *http.Request) error {
	var req struct {
		From     string `json:"from"`
		To       string `json:"to"`
		Amount   int64  `json:"amount"`
		Currency string `json:"currency"`
	}
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	key := r.Header.Get(idempotency.KeyHeader)
	if key == "" || len(key) > 255 {
		return idempotency.ErrKeyRequired
	}

	// Validate the request body.
	var v apperr.ValidationError
	from, err := uuid.Parse(req.From)
	if err != nil {
		v.Add("from", "must be a valid wallet UUID")
	}
	to, err := uuid.Parse(req.To)
	if err != nil {
		v.Add("to", "must be a valid wallet UUID")
	}
	if req.Amount <= 0 {
		v.Add("amount", "must be a positive number of minor units, like 1050 for $10.50")
	}
	if !currencyCode.MatchString(req.Currency) {
		v.Add("currency", "must be a three-letter ISO 4217 currency code, like USD or EUR")
	}
	if err := v.Err(); err != nil {
		return err
	}

	user, _ := authn.UserID(r.Context())
	nt := NewTransfer{UserID: user, IdempotencyKey: key, FromWalletID: from, ToWalletID: to, Amount: req.Amount, Currency: req.Currency}
	t, created, err := h.Store.Create(r.Context(), nt)
	if err != nil {
		return err
	}
	if !created {
		// For a retry the same req gets the same transfer
		if t.From != from || t.To != to || t.Amount != req.Amount || t.Currency != req.Currency {
			return idempotency.ErrKeyRefused
		}
		w.Header().Set(idempotency.ReplayedHeader, "true")
	}
	w.Header().Set("Location", "/v1/transfers/"+t.ID.String())
	httpx.WriteJSON(w, r, http.StatusAccepted, t)
	// for a new transfer, wake the orchestrator to process it. For a retry, the orchestrator is already processing it.
	if created {
		h.wake()
	}
	return nil
}

// get returns the transfer with the given ID. Only the user who created the transfer can see it.
func (h *Handler) get(w http.ResponseWriter, r *http.Request) error {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		return ErrTransferNotFound
	}
	t, err := h.Store.Get(r.Context(), id)
	if err != nil {
		return err
	}
	// Other people's transfers are private, so only the user who created the transfer can see it.
	if user, _ := authn.UserID(r.Context()); t.UserID != user {
		return ErrTransferNotFound
	}
	httpx.WriteJSON(w, r, http.StatusOK, t)
	return nil
}
