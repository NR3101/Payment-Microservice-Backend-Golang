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

// toMoney converts a Money struct from the internal representation to the gRPC representation defined in the walletv1 package. It maps the amount and currency fields accordingly.
func toMoney(m Money) *walletv1.Money {
	return &walletv1.Money{AmountMinor: m.Amount, Currency: m.Currency}
}

// GetWallet handles the GetWallet gRPC request. It retrieves the wallet information for the specified wallet ID, validates the ID format, and returns the wallet details in the response. If the wallet is not found or if there are any errors during processing, it returns an appropriate error.
func (s *GRPCServer) GetWallet(ctx context.Context, req *walletv1.GetWalletRequest) (*walletv1.GetWalletResponse, error) {
	wid, err := parseID("wallet_id", req.GetWalletId())
	if err != nil {
		return nil, err
	}
	acc, err := s.svc.Wallet(ctx, wid)
	if err != nil {
		return nil, err
	}
	w := &walletv1.Wallet{
		Id:         acc.ID.String(),
		Currency:   acc.Currency,
		CreateTime: timestamppb.New(acc.CreatedAt),
	}
	if acc.OwnerID != nil {
		w.OwnerId = acc.OwnerID.String()
	}
	return &walletv1.GetWalletResponse{Wallet: w}, nil
}

// GetBalance handles the GetBalance gRPC request. It retrieves the balance information for the specified wallet ID, validates the ID format, and returns the balance details in the response. If the wallet is not found or if there are any errors during processing, it returns an appropriate error.
func (s *GRPCServer) GetBalance(ctx context.Context, req *walletv1.GetBalanceRequest) (*walletv1.GetBalanceResponse, error) {
	id, err := parseID("wallet_id", req.GetWalletId())
	if err != nil {
		return nil, err
	}
	b, err := s.svc.Balance(ctx, id)
	if err != nil {
		return nil, err
	}
	return &walletv1.GetBalanceResponse{
		WalletId: b.AccountID.String(),
		Balance:  toMoney(Money{Amount: b.Balance, Currency: b.Currency}),
	}, nil
}

// Transfer handles the Transfer gRPC request. It processes a transfer of funds between two wallets, ensuring idempotency by using a unique transfer key. The method validates the request, performs the transfer operation, and returns the transaction details in the response. If the transfer has already been processed (idempotent replay), it indicates this in the response headers.
func (s *GRPCServer) Transfer(ctx context.Context, req *walletv1.TransferRequest) (*walletv1.TransferResponse, error) {
	key, err := transferKey(ctx, req)
	if err != nil {
		return nil, err
	}
	amount := Money{Amount: req.GetAmount().GetAmountMinor(), Currency: req.GetAmount().GetCurrency()}
	stored, err := s.keys.Run(ctx, key, func(tx pgx.Tx) (idempotency.Response, error) {
		tr, err := s.svc.WithTx(tx).Transfer(ctx, req.GetFromWalletId(), req.GetToWalletId(), amount)
		if err != nil {
			return idempotency.Response{}, err
		}
		body, err := proto.Marshal(&walletv1.TransferResponse{
			TransactionId: tr.TransactionID.String(),
			FromWalletId:  tr.From.String(),
			ToWalletId:    tr.To.String(),
			Amount:        toMoney(tr.Amount),
			CreateTime:    timestamppb.New(tr.CreatedAt),
		})
		return idempotency.Response{Status: int(codes.OK), Body: body}, err
	})
	if err != nil {
		return nil, err
	}
	if stored.Replayed {
		grpc.SetHeader(ctx, metadata.Pairs("idempotent-replayed", "true"))
	}
	resp := &walletv1.TransferResponse{}
	if err := proto.Unmarshal(stored.Body, resp); err != nil {
		return nil, fmt.Errorf("decode stored response: %w", err)
	}
	return resp, nil
}

// transferKey generates an idempotency key for a transfer request. It retrieves the user ID from the context, validates the idempotency key provided in the request, and creates a fingerprint based on the request method, path, and body. The resulting idempotency key is used to ensure that repeated requests with the same key are treated as a single operation.
func transferKey(ctx context.Context, req *walletv1.TransferRequest) (idempotency.Key, error) {
	user, ok := authn.UserID(ctx)
	if !ok {
		return idempotency.Key{}, authn.ErrMissingToken
	}
	if k := req.GetIdempotencyKey(); k == "" || len(k) > 255 {
		var v apperr.ValidationError
		v.Add("idempotency_key", "must be 1 to 255 characters")
		return idempotency.Key{}, v.Err()
	}
	// Deterministic marshaling ensures that the same request always produces the same fingerprint, which is crucial for idempotency.
	body, err := proto.MarshalOptions{Deterministic: true}.Marshal(req)
	if err != nil {
		return idempotency.Key{}, err
	}
	fp, err := idempotency.Fingerprint("GRPC", walletv1.WalletService_Transfer_FullMethodName, body)
	if err != nil {
		return idempotency.Key{}, err
	}
	return idempotency.Key{Scope: user.String(), Value: req.GetIdempotencyKey(), Fingerprint: fp}, nil
}
