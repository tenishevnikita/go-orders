//go:build integration

package rpcserver

import (
	"context"
	"testing"

	"example.com/order-service/internal/testdb"
	"github.com/stretchr/testify/require"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
)

func TestDatabaseStatus(t *testing.T) {
	pool := testdb.Open(t)
	ctx := context.Background()
	require.Equal(t, healthpb.HealthCheckResponse_SERVING, databaseStatus(ctx, pool))
	pool.Close()
	require.Equal(t, healthpb.HealthCheckResponse_NOT_SERVING, databaseStatus(ctx, pool))
}
