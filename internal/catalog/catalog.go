package catalog

import (
	"context"

	catalogv1 "example.com/order-service/internal/gen/catalog/v1"
	"example.com/order-service/internal/rpcserver"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

type server struct {
	catalogv1.UnimplementedCatalogServiceServer
	pool *pgxpool.Pool
}

func Register(g *grpc.Server, pool *pgxpool.Pool) {
	catalogv1.RegisterCatalogServiceServer(g, &server{pool: pool})
}

func (s *server) ListProducts(ctx context.Context, _ *emptypb.Empty) (*catalogv1.Products, error) {
	return s.products(ctx, "SELECT id, name, price FROM catalog.products ORDER BY id")
}

func (s *server) GetProducts(ctx context.Context, req *catalogv1.GetProductsRequest) (*catalogv1.Products, error) {
	for _, id := range req.ProductIds {
		if id <= 0 {
			return nil, status.Error(codes.InvalidArgument, "некорректный ID товара")
		}
	}
	// Номер в исходном массиве сохраняет порядок и повторы ID.
	result, err := s.products(ctx, `
 SELECT p.id, p.name, p.price FROM unnest($1::bigint[]) WITH ORDINALITY AS ids(id, pos)
 JOIN catalog.products p ON p.id=ids.id ORDER BY ids.pos`, req.ProductIds)
	if err != nil {
		return nil, err
	}
	if len(result.Products) != len(req.ProductIds) {
		return nil, status.Error(codes.NotFound, "товар не найден")
	}
	return result, nil
}

func (s *server) products(ctx context.Context, query string, args ...any) (*catalogv1.Products, error) {
	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, rpcserver.DatabaseError(ctx, err)
	}
	products, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*catalogv1.Product, error) {
		p := new(catalogv1.Product)
		return p, row.Scan(&p.Id, &p.Name, &p.Price)
	})
	if err != nil {
		return nil, rpcserver.DatabaseError(ctx, err)
	}
	return &catalogv1.Products{Products: products}, nil
}
