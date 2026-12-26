//go:build integration

package postgres_test

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"example.com/order-service/internal/handler"
	"example.com/order-service/internal/order"
	"example.com/order-service/internal/repository/postgres"
	"example.com/order-service/internal/service"
	"example.com/order-service/internal/testdb"
	"github.com/stretchr/testify/require"
)

func TestCancelBlockedStatusUpdate(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	pool := testdb.Open(t)
	repo := postgres.NewOrderRepository(pool)
	created, err := repo.Create(ctx, testOrder())
	require.NoError(t, err)
	testdb.CleanupOrder(t, pool, created.ID)
	before, err := repo.GetByID(ctx, created.ID)
	require.NoError(t, err)

	router := handler.NewRouter(service.NewOrderService(repo), slog.Default())
	server := httptest.NewServer(router)
	t.Cleanup(server.Close)
	tx := testdb.LockOrder(t, ctx, pool, created.ID)
	blockerPID := tx.Conn().PgConn().PID()

	requestCtx, cancelRequest := context.WithCancel(ctx)
	defer cancelRequest()
	url := fmt.Sprintf("%s/api/v1/orders/%d/status", server.URL, created.ID)
	// Декодер может прочитать объект JSON раньше, чем закончится тело запроса.
	body := `{"status":"processing"}` + strings.Repeat(" ", 1024)
	req, err := http.NewRequestWithContext(requestCtx, http.MethodPatch, url, strings.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	done := make(chan error, 1)
	go func() {
		resp, err := server.Client().Do(req)
		if err == nil {
			resp.Body.Close()
		}
		done <- err
	}()

	testdb.WaitForBlockedQuery(t, ctx, pool, blockerPID, true)
	cancelRequest()
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
	case <-ctx.Done():
		t.Fatal("клиент не завершил PATCH после отмены")
	}
	testdb.WaitForBlockedQuery(t, ctx, pool, blockerPID, false)
	require.NoError(t, tx.Rollback(ctx))
	require.Eventually(t, func() bool { return pool.Stat().AcquiredConns() == 0 }, time.Second, time.Millisecond)

	after, err := repo.GetByID(ctx, created.ID)
	require.NoError(t, err)
	require.Equal(t, before, after)
	response := patchStatus(ctx, router, created.ID, order.StatusProcessing)
	require.Equal(t, http.StatusOK, response.Code)
}
