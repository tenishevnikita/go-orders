package cart

import (
	"context"
	"strings"

	cartv1 "example.com/order-service/internal/gen/cart/v1"
	"example.com/order-service/internal/rpcserver"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

type server struct {
	cartv1.UnimplementedCartServiceServer
	pool *pgxpool.Pool
}

func Register(g *grpc.Server, pool *pgxpool.Pool) {
	cartv1.RegisterCartServiceServer(g, &server{pool: pool})
}

func validUser(id string) bool {
	return strings.TrimSpace(id) != "" && !strings.ContainsRune(id, '\x00')
}

func (s *server) GetCart(ctx context.Context, req *cartv1.GetCartRequest) (*cartv1.Cart, error) {
	if !validUser(req.UserId) {
		return nil, status.Error(codes.InvalidArgument, "некорректный владелец")
	}
	rows, err := s.pool.Query(ctx, `SELECT product_id, quantity FROM cart.items WHERE user_id = $1 ORDER BY product_id`, req.UserId)
	if err != nil {
		return nil, rpcserver.DatabaseError(ctx, err)
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*cartv1.Item, error) {
		item := new(cartv1.Item)
		return item, row.Scan(&item.ProductId, &item.Quantity)
	})
	if err != nil {
		return nil, rpcserver.DatabaseError(ctx, err)
	}
	return &cartv1.Cart{Items: items}, nil
}

func (s *server) SetItem(ctx context.Context, req *cartv1.SetItemRequest) (*emptypb.Empty, error) {
	if !validUser(req.UserId) || req.ProductId <= 0 || req.Quantity <= 0 {
		return nil, status.Error(codes.InvalidArgument, "некорректная позиция корзины")
	}
	_, err := s.pool.Exec(ctx, `
 INSERT INTO cart.items (user_id, product_id, quantity) VALUES ($1, $2, $3)
 ON CONFLICT (user_id, product_id) DO UPDATE SET quantity = EXCLUDED.quantity`,
		req.UserId, req.ProductId, req.Quantity)
	if err != nil {
		return nil, rpcserver.DatabaseError(ctx, err)
	}
	return &emptypb.Empty{}, nil
}

func (s *server) DeleteItem(ctx context.Context, req *cartv1.DeleteItemRequest) (*emptypb.Empty, error) {
	if !validUser(req.UserId) || req.ProductId <= 0 {
		return nil, status.Error(codes.InvalidArgument, "некорректная позиция корзины")
	}
	_, err := s.pool.Exec(ctx, "DELETE FROM cart.items WHERE user_id = $1 AND product_id = $2", req.UserId, req.ProductId)
	if err != nil {
		return nil, rpcserver.DatabaseError(ctx, err)
	}
	return &emptypb.Empty{}, nil
}
