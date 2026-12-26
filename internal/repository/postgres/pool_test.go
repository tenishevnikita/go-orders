package postgres_test

import (
	"context"
	"net"
	"testing"
	"time"

	"example.com/order-service/internal/repository/postgres"
	"github.com/stretchr/testify/require"
)

func TestOpenPoolRequiresDatabaseURL(t *testing.T) {
	t.Setenv("DATABASE_URL", "")
	pool, err := postgres.OpenPool(context.Background())
	require.ErrorContains(t, err, "DATABASE_URL")
	require.Nil(t, pool)
}

func TestOpenPoolHidesPassword(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://orders:secret@localhost:bad-port/orders")
	pool, err := postgres.OpenPool(context.Background())
	require.ErrorContains(t, err, "DATABASE_URL")
	require.NotContains(t, err.Error(), "secret")
	require.Nil(t, pool)
}

func TestOpenPoolTimeout(t *testing.T) {
	// Порт открыт, но ответ PostgreSQL не придёт.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer listener.Close()
	t.Setenv("DATABASE_URL", "postgres://orders:secret@"+listener.Addr().String()+"/orders?sslmode=disable")

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	pool, err := postgres.OpenPool(ctx)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Less(t, time.Since(start), time.Second)
	require.Nil(t, pool)
}
