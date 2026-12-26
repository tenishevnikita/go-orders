//go:build integration

package testdb

import (
	"context"
	"os"
	"testing"
	"time"

	"example.com/order-service/internal/repository/postgres"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
)

func Open(t *testing.T) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	require.NotEmpty(t, url, "для интеграционных тестов задайте TEST_DATABASE_URL")
	t.Setenv("DATABASE_URL", url)

	pool, err := postgres.OpenPool(context.Background())
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var database string
	err = pool.QueryRow(ctx, "SELECT current_database()").Scan(&database)
	require.NoError(t, err)
	require.Equal(t, "orders_test", database, "интеграционные тесты разрешены только на orders_test")
	t.Logf("current_database() = %s", database)
	return pool
}

// Пакеты Go запускаются параллельно. Проверки всего списка и числа строк
// не должны видеть заказы, созданные другим пакетом.
func ExclusivePool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := Open(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	tx := begin(t, ctx, pool)
	_, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtext('orders_test'))")
	require.NoError(t, err)
	return pool
}

func CleanupOrder(t *testing.T, pool *pgxpool.Pool, id int64) {
	t.Helper()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, err := pool.Exec(ctx, "DELETE FROM order_status_history WHERE order_id = $1", id)
		require.NoError(t, err)
		_, err = pool.Exec(ctx, "DELETE FROM order_items WHERE order_id = $1", id)
		require.NoError(t, err)
		_, err = pool.Exec(ctx, "DELETE FROM orders WHERE id = $1", id)
		require.NoError(t, err)
	})
}

func begin(t *testing.T, ctx context.Context, pool *pgxpool.Pool) pgx.Tx {
	t.Helper()
	tx, err := pool.Begin(ctx)
	require.NoError(t, err)
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := tx.Rollback(cleanupCtx); err != pgx.ErrTxClosed {
			require.NoError(t, err)
		}
	})
	return tx
}

func LockOrder(t *testing.T, ctx context.Context, pool *pgxpool.Pool, id int64) pgx.Tx {
	t.Helper()
	tx := begin(t, ctx, pool)
	_, err := tx.Exec(ctx, "SELECT id FROM orders WHERE id = $1 FOR UPDATE", id)
	require.NoError(t, err)
	return tx
}

func WaitForBlockedQuery(t *testing.T, ctx context.Context, pool *pgxpool.Pool, blockerPID uint32, wantBlocked bool) {
	t.Helper()
	const query = `
		SELECT EXISTS (
			SELECT FROM pg_stat_activity
			WHERE datname = current_database()
			  AND $1 = ANY(pg_blocking_pids(pid))
		)`
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		var blocked bool
		err := pool.QueryRow(ctx, query, blockerPID).Scan(&blocked)
		require.NoError(t, err, "проверка блокировки PID %d, ожидается blocked=%t", blockerPID, wantBlocked)
		if blocked == wantBlocked {
			t.Logf("PID %d блокирует запрос: %t", blockerPID, blocked)
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("истекло время проверки блокировки PID %d, ожидается blocked=%t", blockerPID, wantBlocked)
		case <-ticker.C:
		}
	}
}
