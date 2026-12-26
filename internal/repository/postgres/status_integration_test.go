//go:build integration

package postgres_test

import (
	"context"
	"encoding/json"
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
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
)

func newStatusTestOrder(t *testing.T, ctx context.Context) (*postgres.OrderRepository, order.Order) {
	t.Helper()
	pool := testdb.ExclusivePool(t)
	repo := postgres.NewOrderRepository(pool)
	created, err := service.NewOrderService(repo).Create(ctx, order.CreateOrderInput{Items: testOrder().Items})
	require.NoError(t, err)
	testdb.CleanupOrder(t, pool, created.ID)
	return repo, created
}

func patchStatus(ctx context.Context, router http.Handler, id int64, status order.Status) *httptest.ResponseRecorder {
	path := fmt.Sprintf("/api/v1/orders/%d/status", id)
	body := strings.NewReader(fmt.Sprintf(`{"status":%q}`, status))
	req := httptest.NewRequest(http.MethodPatch, path, body).WithContext(ctx)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, req)
	return response
}

func TestOrderCreationTime(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	pool := testdb.ExclusivePool(t)
	router := handler.NewRouter(service.NewOrderService(postgres.NewOrderRepository(pool)), slog.Default())
	request := func(method, path, body string, status int, result any) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body)).WithContext(ctx)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		require.Equal(t, status, rec.Code, rec.Body.String())
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), result))
	}

	var created, saved order.Order
	var history []order.StatusChange
	request("POST", "/api/v1/orders", `{"items":[{"name":"Keyboard","quantity":2,"price":150000}]}`, 201, &created)
	testdb.CleanupOrder(t, pool, created.ID)
	path := fmt.Sprintf("/api/v1/orders/%d", created.ID)
	request("GET", path, "", 200, &saved)
	request("GET", path+"/history", "", 200, &history)

	require.Len(t, history, 1)
	require.Equal(t, order.StatusNew, history[0].Status)
	require.False(t, created.CreatedAt.IsZero())
	require.Equal(t, created.CreatedAt.UTC(), saved.CreatedAt.UTC())
	require.Equal(t, created.CreatedAt.UTC(), history[0].ChangedAt.UTC())
}

func TestUpdateStatus(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	repo, created := newStatusTestOrder(t, ctx)
	router := handler.NewRouter(service.NewOrderService(repo), slog.Default())

	for _, status := range []order.Status{order.StatusProcessing, order.StatusCompleted} {
		response := patchStatus(ctx, router, created.ID, status)
		require.Equal(t, http.StatusOK, response.Code)
		var got order.Order
		require.NoError(t, json.Unmarshal(response.Body.Bytes(), &got))
		require.Equal(t, created.ID, got.ID)
		require.Equal(t, status, got.Status)
		require.Equal(t, created.Items, got.Items)
		require.Equal(t, created.TotalPrice, got.TotalPrice)
		require.Equal(t, created.CreatedAt.UTC(), got.CreatedAt.UTC())
	}

	completed, err := repo.GetByID(ctx, created.ID)
	require.NoError(t, err)
	require.Equal(t, order.StatusCompleted, completed.Status)
	require.Len(t, completed.History, 3)
	require.Equal(t, order.StatusNew, completed.History[0].Status)
	require.Equal(t, order.StatusProcessing, completed.History[1].Status)
	require.Equal(t, order.StatusCompleted, completed.History[2].Status)

	response := patchStatus(ctx, router, created.ID, order.StatusCancelled)
	require.Equal(t, http.StatusConflict, response.Code)
	after, err := repo.GetByID(ctx, created.ID)
	require.NoError(t, err)
	require.Equal(t, completed, after)

	response = patchStatus(ctx, router, created.ID+1, order.StatusProcessing)
	require.Equal(t, http.StatusNotFound, response.Code)
}

func TestUpdateStatusRollsBackOnHistoryError(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	repo, created := newStatusTestOrder(t, ctx)
	before, err := repo.GetByID(ctx, created.ID)
	require.NoError(t, err)

	// Дата выходит за диапазон TIMESTAMPTZ и используется только при INSERT в историю.
	change := order.StatusChange{
		Status:    order.StatusProcessing,
		ChangedAt: time.Date(-5000, 1, 1, 0, 0, 0, 0, time.UTC),
	}
	err = repo.UpdateStatus(ctx, created.ID, order.StatusNew, change)
	var pgErr *pgconn.PgError
	require.ErrorAs(t, err, &pgErr)
	require.Equal(t, "22008", pgErr.Code)

	after, err := repo.GetByID(ctx, created.ID)
	require.NoError(t, err)
	require.Equal(t, before, after)
}

// Оба запроса должны прочитать processing и пройти проверку сервиса до первого UPDATE.
type synchronizedRepository struct {
	order.Repository
	ready chan struct{}
	start chan struct{}
}

func (r synchronizedRepository) UpdateStatus(ctx context.Context, id int64, expected order.Status, change order.StatusChange) error {
	r.ready <- struct{}{}
	select {
	case <-r.start:
		return r.Repository.UpdateStatus(ctx, id, expected, change)
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestConcurrentStatusUpdates(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	repo, created := newStatusTestOrder(t, ctx)
	processing, err := service.NewOrderService(repo).UpdateStatus(ctx, created.ID, order.StatusProcessing)
	require.NoError(t, err)

	synced := synchronizedRepository{Repository: repo, ready: make(chan struct{}, 2), start: make(chan struct{})}
	router := handler.NewRouter(service.NewOrderService(synced), slog.Default())
	results := make(chan *httptest.ResponseRecorder, 2)
	for _, status := range []order.Status{order.StatusCompleted, order.StatusCancelled} {
		go func() {
			results <- patchStatus(ctx, router, processing.ID, status)
		}()
	}
	for range 2 {
		select {
		case <-synced.ready:
		case <-ctx.Done():
			t.Fatal("оба запроса не дошли до смены статуса")
		}
	}
	close(synced.start)

	first, second := <-results, <-results
	require.ElementsMatch(t, []int{http.StatusOK, http.StatusConflict}, []int{first.Code, second.Code})
	success := first
	if second.Code == http.StatusOK {
		success = second
	}
	var winner order.Order
	require.NoError(t, json.Unmarshal(success.Body.Bytes(), &winner))
	saved, err := repo.GetByID(ctx, processing.ID)
	require.NoError(t, err)
	require.Contains(t, []order.Status{order.StatusCompleted, order.StatusCancelled}, winner.Status)
	require.Equal(t, winner.Status, saved.Status)
	require.Len(t, saved.History, 3)
	require.Equal(t, order.StatusNew, saved.History[0].Status)
	require.Equal(t, order.StatusProcessing, saved.History[1].Status)
	require.Equal(t, winner.Status, saved.History[2].Status)
}
