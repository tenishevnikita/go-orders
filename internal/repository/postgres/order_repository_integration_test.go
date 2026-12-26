//go:build integration

package postgres_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"example.com/order-service/internal/order"
	"example.com/order-service/internal/repository/postgres"
	"example.com/order-service/internal/testdb"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
)

func testOrder() order.Order {
	now := time.Date(2026, 12, 26, 12, 0, 0, 123456000, time.UTC)
	return order.Order{
		Items: []order.Item{
			{Name: "Пицца", Quantity: 2, Price: 50000},
			{Name: "Кола", Quantity: 1, Price: 15000},
		},
		TotalPrice: 115000,
		Status:     order.StatusNew,
		CreatedAt:  now,
		History:    []order.StatusChange{{Status: order.StatusNew, ChangedAt: now}},
	}
}

type rowCounts struct {
	orders, items, history int64
}

func countRows(t *testing.T, ctx context.Context, pool *pgxpool.Pool) rowCounts {
	t.Helper()
	var counts rowCounts
	err := pool.QueryRow(ctx, `
		SELECT (SELECT count(*) FROM orders),
		       (SELECT count(*) FROM order_items),
		       (SELECT count(*) FROM order_status_history)`).
		Scan(&counts.orders, &counts.items, &counts.history)
	require.NoError(t, err)
	return counts
}

func TestCreateOrder(t *testing.T) {
	pool := testdb.ExclusivePool(t)
	repository := postgres.NewOrderRepository(pool)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	before := countRows(t, ctx, pool)
	want := testOrder()

	created, err := repository.Create(ctx, want)
	require.NoError(t, err)
	require.Positive(t, created.ID)
	testdb.CleanupOrder(t, pool, created.ID)
	want.ID = created.ID
	require.Equal(t, want, created)
	require.Equal(t, rowCounts{before.orders + 1, before.items + 2, before.history + 1}, countRows(t, ctx, pool))

	var status order.Status
	var total int64
	var createdAt time.Time
	err = pool.QueryRow(ctx, "SELECT status, total_price, created_at FROM orders WHERE id = $1", created.ID).
		Scan(&status, &total, &createdAt)
	require.NoError(t, err)
	require.Equal(t, want.Status, status)
	require.Equal(t, want.TotalPrice, total)
	require.True(t, createdAt.Equal(want.CreatedAt))

	for i, item := range want.Items {
		var saved order.Item
		err = pool.QueryRow(ctx, `
			SELECT name, quantity, price FROM order_items
			WHERE order_id = $1 AND position = $2`, created.ID, i+1).
			Scan(&saved.Name, &saved.Quantity, &saved.Price)
		require.NoError(t, err)
		require.Equal(t, item, saved)
	}

	var changedAt time.Time
	err = pool.QueryRow(ctx, "SELECT status, changed_at FROM order_status_history WHERE order_id = $1", created.ID).
		Scan(&status, &changedAt)
	require.NoError(t, err)
	require.Equal(t, order.StatusNew, status)
	require.True(t, changedAt.Equal(createdAt))
}

func TestCreateOrderRollsBackOnInvalidSecondItem(t *testing.T) {
	pool := testdb.ExclusivePool(t)
	repository := postgres.NewOrderRepository(pool)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	before := countRows(t, ctx, pool)
	value := testOrder()
	value.Items[1].Price = 0

	created, err := repository.Create(ctx, value)
	var pgErr *pgconn.PgError
	require.ErrorAs(t, err, &pgErr)
	require.Equal(t, "23514", pgErr.Code)
	require.Equal(t, "order_items_price_check", pgErr.ConstraintName)
	require.Zero(t, created)
	require.Equal(t, before, countRows(t, ctx, pool))
}

func TestReadEmptyOrders(t *testing.T) {
	repository := postgres.NewOrderRepository(testdb.ExclusivePool(t))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	orders, err := repository.List(ctx)
	require.NoError(t, err)
	data, err := json.Marshal(orders)
	require.NoError(t, err)
	require.JSONEq(t, "[]", string(data), "для проверки нужна пустая orders_test")

	_, err = repository.GetByID(ctx, 1)
	require.ErrorIs(t, err, order.ErrOrderNotFound)
}

func TestReadOrdersFromNewPool(t *testing.T) {
	pool := testdb.ExclusivePool(t)
	writer := postgres.NewOrderRepository(pool)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Вставляем более поздний заказ первым, чтобы отличить порядок по времени от порядка по ID.
	later, err := writer.Create(ctx, testOrder())
	require.NoError(t, err)
	testdb.CleanupOrder(t, pool, later.ID)

	value := testOrder()
	value.CreatedAt = later.CreatedAt.Add(-time.Minute)
	value.History[0].ChangedAt = value.CreatedAt
	value.Items = append(value.Items, value.Items[0])
	value.TotalPrice = 215000
	earlier, err := writer.Create(ctx, value)
	require.NoError(t, err)
	testdb.CleanupOrder(t, pool, earlier.ID)

	reader := postgres.NewOrderRepository(testdb.Open(t))
	orders, err := reader.List(ctx)
	require.NoError(t, err)
	require.Len(t, orders, 2)
	for i, want := range []order.Order{earlier, later} {
		got, err := reader.GetByID(ctx, want.ID)
		require.NoError(t, err)
		require.Len(t, got.History, 1)
		require.Equal(t, order.StatusNew, got.History[0].Status)
		require.True(t, got.History[0].ChangedAt.Equal(want.CreatedAt))
		for _, actual := range []order.Order{orders[i], got} {
			require.Equal(t, want.ID, actual.ID)
			require.Equal(t, want.Status, actual.Status)
			require.Equal(t, want.TotalPrice, actual.TotalPrice)
			require.True(t, want.CreatedAt.Equal(actual.CreatedAt))
			require.Equal(t, want.Items, actual.Items)
		}
	}
}

func TestGetByIDReadsCommittedHistory(t *testing.T) {
	pool := testdb.ExclusivePool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	created, err := postgres.NewOrderRepository(pool).Create(ctx, testOrder())
	require.NoError(t, err)
	testdb.CleanupOrder(t, pool, created.ID)
	reader := postgres.NewOrderRepository(testdb.Open(t))

	tx, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, "UPDATE orders SET status = 'completed' WHERE id = $1", created.ID)
	require.NoError(t, err)

	// Другое соединение продолжает видеть прежний заказ, пока запись не завершена.
	before, err := reader.GetByID(ctx, created.ID)
	require.NoError(t, err)
	require.Equal(t, order.StatusNew, before.Status)
	require.Len(t, before.History, 1)
	require.Equal(t, order.StatusNew, before.History[0].Status)

	// Два события с одинаковым временем должны читаться в порядке их ID.
	changedAt := created.CreatedAt.Add(time.Minute)
	_, err = tx.Exec(ctx, `
		INSERT INTO order_status_history (order_id, status, changed_at)
		VALUES ($1, 'processing', $2), ($1, 'completed', $2)`, created.ID, changedAt)
	require.NoError(t, err)
	require.NoError(t, tx.Commit(ctx))

	got, err := reader.GetByID(ctx, created.ID)
	require.NoError(t, err)
	require.Equal(t, created.Items, got.Items)
	require.Equal(t, order.StatusCompleted, got.Status)
	require.Len(t, got.History, 3)
	require.Equal(t, order.StatusNew, got.History[0].Status)
	require.Equal(t, order.StatusProcessing, got.History[1].Status)
	require.Equal(t, order.StatusCompleted, got.History[2].Status)
	require.True(t, got.History[1].ChangedAt.Equal(changedAt))
	require.True(t, got.History[2].ChangedAt.Equal(changedAt))
	data, err := json.Marshal(got)
	require.NoError(t, err)
	require.NotContains(t, string(data), "history")
	require.NotContains(t, string(data), "changed_at")
}
