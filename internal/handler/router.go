package handler

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"

	_ "example.com/order-service/docs"
	"example.com/order-service/internal/order"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/swaggo/http-swagger/v2"
)

type OrderService interface {
	Create(ctx context.Context, input order.CreateOrderInput) (order.Order, error)
	GetByID(ctx context.Context, id int64) (order.Order, error)
	List(ctx context.Context) ([]order.Order, error)
	UpdateStatus(ctx context.Context, id int64, status order.Status) (order.Order, error)
	History(ctx context.Context, id int64) ([]order.StatusChange, error)
}

type Handler struct {
	service OrderService
	logger  *slog.Logger
}

func NewRouter(service OrderService, logger *slog.Logger) chi.Router {
	h := &Handler{service: service, logger: logger}
	router := chi.NewRouter()
	router.Use(middleware.RequestID)
	router.Use(requestLoggingMiddleware(logger))
	router.Use(recoveryMiddleware(logger))

	router.Get("/swagger/*", httpSwagger.Handler())
	router.Get("/health", h.health)
	router.Route("/api/v1/orders", func(r chi.Router) {
		r.Post("/", h.createOrder)
		r.Get("/", h.listOrders)
		r.Get("/{id}", h.getOrder)
		r.Patch("/{id}/status", h.updateStatus)
		r.Get("/{id}/history", h.getHistory)
	})

	return router
}

// @Summary Проверить доступность сервиса
// @Tags health
// @Produce json
// @Success 200 {object} map[string]string "Сервис доступен"
// @Router /health [get]
func (h *Handler) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (h *Handler) parseOrderID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)

	if err != nil {
		writeJSON(w, http.StatusBadRequest, errorResponse{
			Error: "Некорректный ID",
			Code:  "INVALID_ID",
		})
		return 0, false
	}

	return id, true
}

func decodeJSON(w http.ResponseWriter, r *http.Request, input any) bool {
	decoder := json.NewDecoder(r.Body)
	// После EOF net/http отслеживает отключение клиента, пока обработчик ждёт БД.
	if decoder.Decode(input) != nil || decoder.Decode(&struct{}{}) != io.EOF {
		writeJSON(w, http.StatusBadRequest, errorResponse{
			Error: "Некорректный JSON",
			Code:  "INVALID_JSON",
		})
		return false
	}
	return true
}

func writeInternalError(w http.ResponseWriter) {
	writeJSON(w, http.StatusInternalServerError, errorResponse{
		Error: "Внутренняя ошибка сервера",
		Code:  "INTERNAL_ERROR",
	})
}

func (h *Handler) handleServiceError(w http.ResponseWriter, err error) {
	if errors.Is(err, order.ErrOrderNotFound) {
		writeJSON(w, http.StatusNotFound, errorResponse{
			Error: "Заказ не найден",
			Code:  "ORDER_NOT_FOUND",
		})
		return
	}

	if errors.Is(err, order.ErrInvalidOrder) {
		writeJSON(w, http.StatusBadRequest, errorResponse{
			Error: "Некорректные данные заказа",
			Code:  "INVALID_ORDER",
		})
		return
	}

	if errors.Is(err, order.ErrInvalidStatus) {
		writeJSON(w, http.StatusBadRequest, errorResponse{
			Error: "Неизвестный статус заказа",
			Code:  "INVALID_STATUS",
		})
		return
	}

	if errors.Is(err, order.ErrInvalidStatusTransition) {
		writeJSON(w, http.StatusConflict, errorResponse{
			Error: "Недопустимый переход статуса заказа",
			Code:  "INVALID_STATUS_TRANSITION",
		})
		return
	}

	h.logger.Error("Внутренняя ошибка сервиса", "error", err)
	writeInternalError(w)
}

// @Summary Получить список заказов
// @Tags orders
// @Produce json
// @Success 200 {array} order.Order
// @Failure 500 {object} errorResponse
// @Router /api/v1/orders [get]
func (h *Handler) listOrders(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	orders, err := h.service.List(ctx)
	if err != nil {
		h.handleServiceError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, orders)
}

// @Summary Получить заказ по ID
// @Tags orders
// @Produce json
// @Param id path int true "ID заказа"
// @Success 200 {object} order.Order
// @Failure 400 {object} errorResponse
// @Failure 404 {object} errorResponse
// @Failure 500 {object} errorResponse
// @Router /api/v1/orders/{id} [get]
func (h *Handler) getOrder(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	id, ok := h.parseOrderID(w, r)
	if !ok {
		return
	}

	o, err := h.service.GetByID(ctx, id)

	if err != nil {
		h.handleServiceError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, o)
}

// @Summary Получить историю статусов заказа
// @Tags orders
// @Produce json
// @Param id path int true "ID заказа"
// @Success 200 {array} order.StatusChange
// @Failure 400 {object} errorResponse "Некорректный ID"
// @Failure 404 {object} errorResponse "Заказ не найден"
// @Failure 500 {object} errorResponse "Внутренняя ошибка сервера"
// @Router /api/v1/orders/{id}/history [get]
func (h *Handler) getHistory(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, ok := h.parseOrderID(w, r)
	if !ok {
		return
	}

	history, err := h.service.History(ctx, id)

	if err != nil {
		h.handleServiceError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, history)
}

// @Summary Создать заказ
// @Tags orders
// @Accept json
// @Produce json
// @Param input body order.CreateOrderInput true "Данные заказа"
// @Success 201 {object} order.Order
// @Failure 400 {object} errorResponse
// @Failure 500 {object} errorResponse
// @Router /api/v1/orders [post]
func (h *Handler) createOrder(w http.ResponseWriter, r *http.Request) {
	var input order.CreateOrderInput

	ok := decodeJSON(w, r, &input)

	if !ok {
		return
	}

	createdOrder, err := h.service.Create(r.Context(), input)

	if err != nil {
		h.handleServiceError(w, err)
		return
	}

	writeJSON(w, http.StatusCreated, createdOrder)
}

// @Summary Изменить статус заказа
// @Tags orders
// @Accept json
// @Produce json
// @Param id path int true "ID заказа"
// @Param input body order.UpdateStatusInput true "Новый статус заказа"
// @Success 200 {object} order.Order
// @Failure 400 {object} errorResponse "Некорректный ID, JSON или статус"
// @Failure 404 {object} errorResponse "Заказ не найден"
// @Failure 409 {object} errorResponse "Недопустимый переход статуса заказа"
// @Failure 500 {object} errorResponse "Внутренняя ошибка сервера"
// @Router /api/v1/orders/{id}/status [patch]
func (h *Handler) updateStatus(w http.ResponseWriter, r *http.Request) {
	var input order.UpdateStatusInput
	ok := decodeJSON(w, r, &input)
	if !ok {
		return
	}

	id, ok := h.parseOrderID(w, r)
	if !ok {
		return
	}

	updatedOrder, err := h.service.UpdateStatus(r.Context(), id, input.Status)

	if err != nil {
		h.handleServiceError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, updatedOrder)
}

type errorResponse struct {
	Error string `json:"error"`
	Code  string `json:"code"`
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
