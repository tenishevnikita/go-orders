package handler_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"example.com/order-service/internal/handler"
	"example.com/order-service/internal/order"
	"github.com/stretchr/testify/require"
)

type stubService struct {
	result order.Order
	list   []order.Order
	err    error

	calls  []string
	items  []order.Item
	id     int64
	status order.Status
}

func (s *stubService) Create(_ context.Context, input order.CreateOrderInput) (order.Order, error) {
	s.calls = append(s.calls, "Create")
	s.items = input.Items
	return s.result, s.err
}

func (s *stubService) GetByID(_ context.Context, id int64) (order.Order, error) {
	s.calls = append(s.calls, "GetByID")
	s.id = id
	return s.result, s.err
}

func (s *stubService) List(context.Context) ([]order.Order, error) {
	s.calls = append(s.calls, "List")
	return s.list, s.err
}

func (s *stubService) UpdateStatus(_ context.Context, id int64, status order.Status) (order.Order, error) {
	s.calls = append(s.calls, "UpdateStatus")
	s.id, s.status = id, status
	return s.result, s.err
}

func (s *stubService) History(_ context.Context, id int64) ([]order.StatusChange, error) {
	s.calls = append(s.calls, "History")
	s.id = id
	return s.result.History, s.err
}

func checkResponse(t *testing.T, service *stubService, method, path, body string, status int, wantJSON string) {
	t.Helper()
	router := handler.NewRouter(service, slog.New(slog.NewTextHandler(io.Discard, nil)))
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	require.Equal(t, status, rec.Code, rec.Body.String())
	require.Equal(t, "application/json", rec.Result().Header.Get("Content-Type"))
	require.JSONEq(t, wantJSON, rec.Body.String())
}

func TestOrderRoutes(t *testing.T) {
	const path = "/api/v1/orders"
	const items = `[{"name":"Keyboard","quantity":2,"price":150000},{"name":"Mouse","quantity":1,"price":10000}]`
	const createdJSON = `{"id":42,"items":` + items + `,"total_price":310000,"status":"new","created_at":"2026-12-26T12:00:00Z"}`
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	created := order.Order{
		ID: 42, Status: order.StatusNew, TotalPrice: 310000, CreatedAt: now,
		Items: []order.Item{
			{Name: "Keyboard", Quantity: 2, Price: 150000},
			{Name: "Mouse", Quantity: 1, Price: 10000},
		},
		History: []order.StatusChange{{Status: order.StatusNew, ChangedAt: now}},
	}

	t.Run("health", func(t *testing.T) {
		s := &stubService{}
		checkResponse(t, s, "GET", "/health", "", 200, `{"status":"ok"}`)
		require.Empty(t, s.calls)
	})
	t.Run("создание", func(t *testing.T) {
		s := &stubService{result: created}
		checkResponse(t, s, "POST", path, `{"items":`+items+`}   `, 201, createdJSON)
		require.Equal(t, []string{"Create"}, s.calls)
		require.Equal(t, created.Items, s.items)
	})
	t.Run("пустой список", func(t *testing.T) {
		s := &stubService{list: []order.Order{}}
		checkResponse(t, s, "GET", path, "", 200, "[]")
		require.Equal(t, []string{"List"}, s.calls)
	})
	t.Run("список", func(t *testing.T) {
		s := &stubService{list: []order.Order{created}}
		checkResponse(t, s, "GET", path, "", 200, "["+createdJSON+"]")
		require.Equal(t, []string{"List"}, s.calls)
	})
	t.Run("чтение", func(t *testing.T) {
		s := &stubService{result: created}
		checkResponse(t, s, "GET", path+"/42", "", 200, createdJSON)
		require.Equal(t, []string{"GetByID"}, s.calls)
		require.Equal(t, int64(42), s.id)
	})
	t.Run("смена статуса", func(t *testing.T) {
		s := &stubService{result: created}
		s.result.Status = order.StatusProcessing
		checkResponse(t, s, "PATCH", path+"/42/status", `{"status":"processing"}   `, 200,
			strings.Replace(createdJSON, `"new"`, `"processing"`, 1))
		require.Equal(t, []string{"UpdateStatus"}, s.calls)
		require.Equal(t, int64(42), s.id)
		require.Equal(t, order.StatusProcessing, s.status)
	})
	t.Run("история", func(t *testing.T) {
		s := &stubService{result: created}
		checkResponse(t, s, "GET", path+"/42/history", "", 200, `[{"status":"new","changed_at":"2026-12-26T12:00:00Z"}]`)
		require.Equal(t, []string{"History"}, s.calls)
		require.Equal(t, int64(42), s.id)
	})
}

func TestInvalidRequestSkipsService(t *testing.T) {
	const invalidID = `{"error":"Некорректный ID","code":"INVALID_ID"}`
	const invalidJSON = `{"error":"Некорректный JSON","code":"INVALID_JSON"}`
	for _, tt := range []struct {
		method, suffix, body, want string
	}{
		{"GET", "/abc", "", invalidID},
		{"GET", "/abc/history", "", invalidID},
		{"PATCH", "/abc/status", `{"status":"processing"}`, invalidID},
		{"POST", "", "", invalidJSON},
		{"POST", "", `{} {}`, invalidJSON},
		{"PATCH", "/42/status", `{"status":"processing"} {}`, invalidJSON},
		{"PATCH", "/42/status", `{"status":`, invalidJSON},
	} {
		t.Run(tt.method+tt.suffix+" "+tt.body, func(t *testing.T) {
			s := &stubService{}
			checkResponse(t, s, tt.method, "/api/v1/orders"+tt.suffix, tt.body, 400, tt.want)
			require.Empty(t, s.calls)
		})
	}
}

func TestServiceErrors(t *testing.T) {
	for _, tt := range []struct {
		method, suffix, body, call string
		err                        error
		status                     int
		want                       string
	}{
		{"POST", "", `{"items":[]}`, "Create", order.ErrInvalidOrder, 400,
			`{"error":"Некорректные данные заказа","code":"INVALID_ORDER"}`},
		{"PATCH", "/42/status", `{"status":"bad"}`, "UpdateStatus", order.ErrInvalidStatus, 400,
			`{"error":"Неизвестный статус заказа","code":"INVALID_STATUS"}`},
		{"GET", "/42", "", "GetByID", order.ErrOrderNotFound, 404,
			`{"error":"Заказ не найден","code":"ORDER_NOT_FOUND"}`},
		{"GET", "/42/history", "", "History", order.ErrOrderNotFound, 404,
			`{"error":"Заказ не найден","code":"ORDER_NOT_FOUND"}`},
		{"PATCH", "/42/status", `{"status":"cancelled"}`, "UpdateStatus", order.ErrInvalidStatusTransition, 409,
			`{"error":"Недопустимый переход статуса заказа","code":"INVALID_STATUS_TRANSITION"}`},
		{"GET", "", "", "List", errors.New("postgres: connection refused"), 500,
			`{"error":"Внутренняя ошибка сервера","code":"INTERNAL_ERROR"}`},
	} {
		t.Run(fmt.Sprintf("%s_%d", tt.call, tt.status), func(t *testing.T) {
			s := &stubService{err: fmt.Errorf("внутренние детали: %w", tt.err)}
			checkResponse(t, s, tt.method, "/api/v1/orders"+tt.suffix, tt.body, tt.status, tt.want)
			require.Equal(t, []string{tt.call}, s.calls)
		})
	}
}
