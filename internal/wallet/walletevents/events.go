package walletevents

import (
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go/jetstream"
)

// Stream is the JetStream stream name for every event the wallet service publishes.
const Stream = "WALLET"

// Event Types. A type names the service, what happened and the version of the event. A breaking change is a new version published next to the old one, so that consumers can migrate at their own pace.
const (
	WalletCreated     = "wallet.wallet.created.v1"
	DepositCompleted  = "wallet.deposit.completed.v1"
	TransferCompleted = "wallet.transfer.completed.v1"
)

// Subject is the subject events of type t are published to like "wallet.events.wallet.created.v1". Consumers can filter on parts of it using wildcards like "wallet.events.wallet.*" or "wallet.>".
func Subject(t string) string {
	return "wallet.events." + strings.TrimPrefix(t, "wallet.")
}

// StreamConfig returns the configuration for the WALLET stream. It is used to create or update the stream at startup.
func StreamConfig(replicas int) jetstream.StreamConfig {
	return jetstream.StreamConfig{
		Name:        Stream,
		Description: "Everything that happens in the wallet service.",
		Subjects:    []string{"wallet.events.>"},
		Storage:     jetstream.FileStorage,
		Replicas:    replicas,
		// Events stay for 30 days, whether read or not, so a new consumer can replay history and a broken one can catch up.
		Retention: jetstream.LimitsPolicy,
		MaxAge:    30 * 24 * time.Hour,
		MaxBytes:  1 << 30, // 1 GB
		Discard:   jetstream.DiscardOld,
		// A message with a Nats-Msg-Id seen in the last 10 minutes is considered a duplicate and it is acknowledged and dropped.
		Duplicates: 10 * time.Minute,
	}
}

// Wallet type for events.
type Wallet struct {
	ID       uuid.UUID `json:"id"`
	OwnerID  uuid.UUID `json:"owner_id"`
	Currency string    `json:"currency"`
}

// Deposit is the data for deposit.completed events. It is published after a successful deposit from outside to one of the caller's wallets.
type Deposit struct {
	TransactionID uuid.UUID `json:"transaction_id"`
	Wallet        Wallet    `json:"wallet"`
	Amount        int64     `json:"amount"`
}

// Transfer is the data for transfer.completed events. It is published after a successful transfer from one wallet to another wallet with the same currency.
type Transfer struct {
	TransactionID uuid.UUID `json:"transaction_id"`
	From          Wallet    `json:"from_wallet"`
	To            Wallet    `json:"to_wallet"`
	Amount        int64     `json:"amount"`
}
