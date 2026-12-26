//go:build integration

package catalog_test

import (
	"context"
	"testing"
	"time"

	"example.com/order-service/internal/catalog"
	catalogv1 "example.com/order-service/internal/gen/catalog/v1"
	"example.com/order-service/internal/testdb"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

func TestCatalog(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client := catalogv1.NewCatalogServiceClient(testdb.Serve(t, catalog.Register))
	list, err := client.ListProducts(ctx, &emptypb.Empty{})
	require.NoError(t, err)
	require.Len(t, list.Products, 3)
	require.Equal(t, int64(1), list.Products[0].Id)
	require.Equal(t, "Пицца", list.Products[0].Name)
	require.Equal(t, int64(100000), list.Products[0].Price)
	get := func(ids ...int64) (*catalogv1.Products, error) {
		return client.GetProducts(ctx, &catalogv1.GetProductsRequest{ProductIds: ids})
	}
	result, err := get(3, 1, 3)
	require.NoError(t, err)
	require.Len(t, result.Products, 3)
	for i, id := range []int64{3, 1, 3} {
		require.Equal(t, id, result.Products[i].Id)
	}
	empty, err := get()
	require.NoError(t, err)
	require.Empty(t, empty.Products)
	_, err = get(1, 999)
	require.Equal(t, codes.NotFound, status.Code(err))
	_, err = get(0)
	require.Equal(t, codes.InvalidArgument, status.Code(err))
}
