package wallet

import (
	"context"
	"fmt"

	walletv1 "github.com/NR3101/payments/gen/go/wallet/v1"
	"github.com/NR3101/payments/internal/platform/apperr"
	"github.com/NR3101/payments/internal/platform/authn"
	"github.com/NR3101/payments/internal/platform/idempotency"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// GRPCServer is a gRPC server that implements the WalletService defined in the walletv1 package. It provides methods to handle wallet-related operations, such as retrieving wallet information. The server uses a Service instance to perform business logic and an idempotency.Store to manage idempotent operations.
type GRPCServer struct {
	walletv1.UnimplementedWalletServiceServer
	svc  *Service
	keys *idempotency.Store
}

func NewGRPCServer(svc *Service, keys *idempotency.Store) *GRPCServer {
	return &GRPCServer{svc: svc, keys: keys}
}

// parseID is a helper function that parses a string ID into a UUID. It validates the format of the ID and returns an error if the ID is not a valid UUID.
func parseID(field, id string) (uuid.UUID, error) {
	wid, err := uuid.Parse(id)
	if err != nil {
		var v apperr.ValidationError
		v.Add(field, "must be a valid UUID")
		return uuid.Nil, v.Err()
	}
	return wid, nil
}

// toMoney converts a Money struct from the internal representation to the gRPC representation defined in the walletv1 package.
func toMoney(m Money) *walletv1.Money {
	return &walletv1.Money{AmountMinor: m.Amount, Currency: m.Currency}
}

// fromMoney converts a Money struct from the gRPC representation to the internal representation.
func fromMoney(m *walletv1.Money) Money {
	return Money{Amount: m.GetAmountMinor(), Currency: m.GetCurrency()}
}

// CreateWallet handles the CreateWallet gRPC request. It creates a new wallet for the caller in the specified currency. The method validates the request, performs the wallet creation operation, and returns the wallet details in the response.
func (s *GRPCServer) CreateWallet(ctx context.Context, req *walletv1.CreateWalletRequest) (*walletv1.CreateWalletResponse, error) {
	acc, err := s.svc.CreateWallet(ctx, caller(ctx).String(), req.GetCurrency())
	if err != nil {
		return nil, err
	}
	return &walletv1.CreateWalletResponse{Wallet: walletPB(acc)}, nil
}

// GetWallet handles the GetWallet gRPC request. It retrieves the wallet information for the specified wallet ID, validates the ID format, and returns the wallet details in the response. If the wallet is not found or if there are any errors during processing, it returns an appropriate error.
func (s *GRPCServer) GetWallet(ctx context.Context, req *walletv1.GetWalletRequest) (*walletv1.GetWalletResponse, error) {
	wid, err := parseID("wallet_id", req.GetWalletId())
	if err != nil {
		return nil, err
	}
	acc, err := s.svc.As(caller(ctx)).Wallet(ctx, wid)
	if err != nil {
		return nil, err
	}
	return &walletv1.GetWalletResponse{Wallet: walletPB(acc)}, nil
}

// walletPB converts an internal Account struct to the gRPC Wallet message defined in the walletv1 package.
func walletPB(acc Account) *walletv1.Wallet {
	w := &walletv1.Wallet{
		Id:         acc.ID.String(),
		Currency:   acc.Currency,
		CreateTime: timestamppb.New(acc.CreatedAt),
	}
	if acc.OwnerID != nil {
		w.OwnerId = acc.OwnerID.String()
	}
	return w
}

// GetBalance handles the GetBalance gRPC request. It retrieves the balance information for the specified wallet ID, validates the ID format, and returns the balance details in the response. If the wallet is not found or if there are any errors during processing, it returns an appropriate error.
func (s *GRPCServer) GetBalance(ctx context.Context, req *walletv1.GetBalanceRequest) (*walletv1.GetBalanceResponse, error) {
	id, err := parseID("wallet_id", req.GetWalletId())
	if err != nil {
		return nil, err
	}
	b, err := s.svc.As(caller(ctx)).Balance(ctx, id)
	if err != nil {
		return nil, err
	}
	return &walletv1.GetBalanceResponse{
		WalletId: b.AccountID.String(),
		Balance:  toMoney(Money{Amount: b.Balance, Currency: b.Currency}),
	}, nil
}

// Deposit handles the Deposit gRPC request. It deposits money from outside to one of the caller's wallets, ensuring that the operation is idempotent by using an idempotency key. The method validates the request, performs the deposit operation, and returns the transaction details in the response.
func (s *GRPCServer) Deposit(ctx context.Context, req *walletv1.DepositRequest) (*walletv1.DepositResponse, error) {
	id, err := parseID("wallet_id", req.GetWalletId())
	if err != nil {
		return nil, err
	}
	amount := fromMoney(req.GetAmount())
	resp := &walletv1.DepositResponse{}
	err = s.once(ctx, req.GetIdempotencyKey(), req, resp, func(svc *Service) (proto.Message, error) {
		tx, err := svc.Deposit(ctx, id, amount)
		if err != nil {
			return nil, err
		}
		return &walletv1.DepositResponse{
			TransactionId: tx.ID.String(),
			WalletId:      id.String(),
			Amount:        toMoney(amount),
			CreateTime:    timestamppb.New(tx.CreatedAt),
		}, nil
	})
	if err != nil {
		return nil, err
	}
	return resp, nil
}

// Transfer handles the Transfer gRPC request. It transfers money from one wallet to another wallet with the same currency. The method ensures that the transfer operation is idempotent by using an idempotency key. It validates the request, performs the transfer operation, and returns the transaction details in the response.
func (s *GRPCServer) Transfer(ctx context.Context, req *walletv1.TransferRequest) (*walletv1.TransferResponse, error) {
	amount := fromMoney(req.GetAmount())
	resp := &walletv1.TransferResponse{}
	err := s.once(ctx, req.GetIdempotencyKey(), req, resp, func(svc *Service) (proto.Message, error) {
		tr, err := svc.Transfer(ctx, req.GetFromWalletId(), req.GetToWalletId(), amount)
		if err != nil {
			return nil, err
		}
		return &walletv1.TransferResponse{
			TransactionId: tr.TransactionID.String(),
			FromWalletId:  tr.From.String(),
			ToWalletId:    tr.To.String(),
			Amount:        toMoney(tr.Amount),
			CreateTime:    timestamppb.New(tr.CreatedAt),
		}, nil
	})
	if err != nil {
		return nil, err
	}
	return resp, nil
}

// once is a helper method that ensures that a given operation is executed only once per idempotency key. It checks if the operation has already been performed for the given key and request, and if so, it returns the stored response. If not, it executes the provided function to perform the operation and stores the result for future requests with the same key.
func (s *GRPCServer) once(
	ctx context.Context, value string, req, out proto.Message,
	do func(svc *Service) (proto.Message, error),
) error {
	key, err := requestKey(ctx, value, req)
	if err != nil {
		return err
	}
	stored, err := s.keys.Run(ctx, key, func(tx pgx.Tx) (idempotency.Response, error) {
		resp, err := do(s.svc.As(caller(ctx)).WithTx(tx))
		if err != nil {
			return idempotency.Response{}, err
		}
		body, err := proto.Marshal(resp)
		return idempotency.Response{Status: int(codes.OK), Body: body}, err
	})
	if err != nil {
		return err
	}
	if stored.Replayed {
		grpc.SetHeader(ctx, metadata.Pairs("idempotent-replayed", "true"))
	}
	if err := proto.Unmarshal(stored.Body, out); err != nil {
		return fmt.Errorf("decode stored response: %w", err)
	}
	return nil
}

// requestKey generates an idempotency key for a gRPC request. It extracts the user ID from the context, validates the provided idempotency key value, and creates a deterministic fingerprint of the request. The function returns an idempotency.Key that uniquely identifies the request for idempotent operations.
func requestKey(ctx context.Context, value string, req proto.Message) (idempotency.Key, error) {
	user, ok := authn.UserID(ctx)
	if !ok {
		return idempotency.Key{}, authn.ErrMissingToken
	}
	if value == "" || len(value) > 255 {
		var v apperr.ValidationError
		v.Add("idempotency_key", "must be 1 to 255 characters")
		return idempotency.Key{}, v.Err()
	}
	// Deterministic marshaling ensures that the same request always produces the same fingerprint, which is crucial for idempotency.
	body, err := proto.MarshalOptions{Deterministic: true}.Marshal(req)
	if err != nil {
		return idempotency.Key{}, err
	}
	method, _ := grpc.Method(ctx)
	fp, err := idempotency.Fingerprint("GRPC", method, body)
	if err != nil {
		return idempotency.Key{}, err
	}
	return idempotency.Key{Scope: user.String(), Value: value, Fingerprint: fp}, nil
}

// HoldServer serves the HoldService gRPC service. It trusts the caller to provide which user it acts for.
type HoldServer struct {
	walletv1.UnimplementedHoldServiceServer
	svc *Service
}

func NewHoldServer(svc *Service) *HoldServer {
	return &HoldServer{svc: svc}
}

// Hold sets the money aside from the owner's wallet.
func (s *HoldServer) Hold(ctx context.Context, req *walletv1.HoldRequest) (*walletv1.HoldResponse, error) {
	id, err := parseID("hold_id", req.GetHoldId())
	if err != nil {
		return nil, err
	}
	owner, err := parseID("owner_id", req.GetOwnerId())
	if err != nil {
		return nil, err
	}
	wid, err := parseID("wallet_id", req.GetWalletId())
	if err != nil {
		return nil, err
	}
	h, err := s.svc.As(owner).Hold(ctx, id, wid, fromMoney(req.GetAmount()))
	if err != nil {
		return nil, err
	}
	return &walletv1.HoldResponse{Hold: holdPB(h)}, nil
}

// Capture pays the held money to the intended recipient.No need for user context here as anyone can send the money to the recipient.
func (s *HoldServer) Capture(ctx context.Context, req *walletv1.CaptureRequest) (*walletv1.CaptureResponse, error) {
	id, err := parseID("hold_id", req.GetHoldId())
	if err != nil {
		return nil, err
	}
	to, err := parseID("to_wallet_id", req.GetToWalletId())
	if err != nil {
		return nil, err
	}
	h, err := s.svc.Capture(ctx, id, to)
	if err != nil {
		return nil, err
	}
	return &walletv1.CaptureResponse{Hold: holdPB(h)}, nil
}

// Release returns the held money back to the wallet it came from.
func (s *HoldServer) Release(ctx context.Context, req *walletv1.ReleaseRequest) (*walletv1.ReleaseResponse, error) {
	id, err := parseID("hold_id", req.GetHoldId())
	if err != nil {
		return nil, err
	}
	h, err := s.svc.Release(ctx, id)
	if err != nil {
		return nil, err
	}
	return &walletv1.ReleaseResponse{Hold: holdPB(h)}, nil
}

func holdPB(h Hold) *walletv1.Hold {
	return &walletv1.Hold{
		Id:       h.ID.String(),
		WalletId: h.WalletID.String(),
		Amount:   toMoney(Money{Amount: h.Amount, Currency: h.Currency}),
		Status:   string(h.Status),
	}
}
