//go:build integration

package cart_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"example.com/order-service/internal/cart"
	cartv1 "example.com/order-service/internal/gen/cart/v1"
	"example.com/order-service/internal/testdb"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestCart(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	a := fmt.Sprintf("cart-test-%d", time.Now().UnixNano())
	b := a + "-b"
	pool := testdb.Open(t)
	defer func() {
		_, err := pool.Exec(context.Background(), "DELETE FROM cart.items WHERE user_id IN ($1,$2)", a, b)
		require.NoError(t, err)
	}()
	var client cartv1.CartServiceClient
	set := func(user string, qty int32) error {
		_, err := client.SetItem(ctx, &cartv1.SetItemRequest{UserId: user, ProductId: 1, Quantity: qty})
		return err
	}
	check := func(user string, qty int32) {
		t.Helper()
		result, err := client.GetCart(ctx, &cartv1.GetCartRequest{UserId: user})
		require.NoError(t, err)
		if qty == 0 {
			require.Empty(t, result.Items)
			return
		}
		require.Len(t, result.Items, 1)
		require.Equal(t, int64(1), result.Items[0].ProductId)
		require.Equal(t, qty, result.Items[0].Quantity)
	}
	if !t.Run("запись", func(t *testing.T) {
		client = cartv1.NewCartServiceClient(testdb.Serve(t, cart.Register))
		require.NoError(t, set(a, 2))
		require.NoError(t, set(a, 2))
		require.NoError(t, set(b, 7))
	}) {
		return
	}
	// После подтеста прежний сервер остановлен и его пул закрыт.
	client = cartv1.NewCartServiceClient(testdb.Serve(t, cart.Register))
	check(a, 2)
	check(b, 7)
	require.NoError(t, set(a, 3))
	require.Equal(t, codes.InvalidArgument, status.Code(set(a, 0)))
	require.Equal(t, codes.InvalidArgument, status.Code(set(a, -1)))
	require.Equal(t, codes.InvalidArgument, status.Code(set("", 1)))
	check(a, 3)

	// Отменяем запрос, когда SQL уже ждёт блокировку строки.
	tx, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer tx.Rollback(context.Background())
	_, err = tx.Exec(ctx, "SELECT 1 FROM cart.items WHERE user_id=$1 FOR UPDATE", a)
	require.NoError(t, err)
	blockerPID := tx.Conn().PgConn().PID()
	call, stop := context.WithCancel(ctx)
	defer stop()
	result := make(chan error, 1)
	go func() {
		_, err := client.SetItem(call, &cartv1.SetItemRequest{UserId: a, ProductId: 1, Quantity: 9})
		result <- err
	}()
	testdb.WaitForBlockedQuery(t, ctx, pool, blockerPID, true)
	stop()
	require.Equal(t, codes.Canceled, status.Code(<-result))
	testdb.WaitForBlockedQuery(t, ctx, pool, blockerPID, false)
	require.NoError(t, tx.Rollback(ctx))
	check(a, 3)
	for i := 0; i < 2; i++ {
		_, err = client.DeleteItem(ctx, &cartv1.DeleteItemRequest{UserId: a, ProductId: 1})
		require.NoError(t, err)
	}
	check(a, 0)
	check(b, 7)
}
