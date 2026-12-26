//go:build integration

package postgres_test

import (
	"context"
	"testing"
	"time"

	"example.com/order-service/internal/testdb"
	"github.com/stretchr/testify/require"
)

func TestPostgresConnection(t *testing.T) {
	pool := testdb.Open(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var value int
	err := pool.QueryRow(ctx, "SELECT 1").Scan(&value)
	require.NoError(t, err)
	require.Equal(t, 1, value)
	t.Logf("SELECT 1 = %d", value)
}
