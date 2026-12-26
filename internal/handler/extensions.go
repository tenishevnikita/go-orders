package handler

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"example.com/order-service/internal/auth"
	cartv1 "example.com/order-service/internal/gen/cart/v1"
	catalogv1 "example.com/order-service/internal/gen/catalog/v1"
	"example.com/order-service/internal/order"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

type gateway struct {
	catalog catalogv1.CatalogServiceClient
	cart    cartv1.CartServiceClient
}

func RegisterExtensions(r chi.Router, catalog catalogv1.CatalogServiceClient, cart cartv1.CartServiceClient, tokens *auth.Tokens) {
	g := gateway{catalog: catalog, cart: cart}
	r.With(validateRequestID).Get("/api/v1/catalog", g.listProducts)
	r.Route("/api/v1/cart", func(r chi.Router) {
		r.Use(validateRequestID)
		r.Get("/", requireUser(tokens, g.getCart))
		r.Put("/items/{product_id}", requireUser(tokens, g.setItem))
		r.Delete("/items/{product_id}", requireUser(tokens, g.deleteItem))
	})
}

func validateRequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, ch := range middleware.GetReqID(r.Context()) {
			if ch < ' ' || ch > '~' {
				writeJSON(w, http.StatusBadRequest, errorResponse{Error: "Некорректный X-Request-Id", Code: "INVALID_REQUEST_ID"})
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func rpcContext(r *http.Request) (context.Context, context.CancelFunc) {
	ctx := r.Context()
	ctx = metadata.AppendToOutgoingContext(ctx, "x-request-id", middleware.GetReqID(ctx))
	return context.WithTimeout(ctx, 3*time.Second)
}

func writeRPCError(w http.ResponseWriter, err error) {
	switch status.Code(err) {
	case codes.InvalidArgument:
		writeJSON(w, 400, errorResponse{Error: "Некорректные данные", Code: "INVALID_ARGUMENT"})
	case codes.NotFound:
		writeJSON(w, 404, errorResponse{Error: "Товар не найден", Code: "PRODUCT_NOT_FOUND"})
	case codes.Unavailable:
		writeJSON(w, 503, errorResponse{Error: "Сервис недоступен", Code: "SERVICE_UNAVAILABLE"})
	case codes.DeadlineExceeded:
		writeJSON(w, 504, errorResponse{Error: "Истекло время ожидания сервиса", Code: "SERVICE_TIMEOUT"})
	default:
		writeInternalError(w)
	}
}

type product struct {
	ID    int64  `json:"id" example:"1"`
	Name  string `json:"name" example:"Пицца"`
	Price int64  `json:"price" example:"100000"`
}

type cartResponse struct {
	Items []order.Item `json:"items" validate:"required"`
}

type quantityInput struct {
	Quantity int32 `json:"quantity" format:"int32" validate:"required,min=1,max=2147483647" example:"2"`
}

// @Summary Получить товары и цены в копейках
// @Tags catalog
// @Param X-Request-Id header string false "Печатные символы ASCII"
// @Produce json
// @Success 200 {array} product
// @Failure 400,500,503,504 {object} errorResponse
// @Router /api/v1/catalog [get]
func (g gateway) listProducts(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := rpcContext(r)
	defer cancel()
	list, err := g.catalog.ListProducts(ctx, &emptypb.Empty{})
	if err != nil {
		writeRPCError(w, err)
		return
	}
	result := make([]product, len(list.Products))
	for i, p := range list.Products {
		result[i] = product{ID: p.Id, Name: p.Name, Price: p.Price}
	}
	writeJSON(w, http.StatusOK, result)
}

func (g gateway) products(ctx context.Context, ids []int64) ([]*catalogv1.Product, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	reply, err := g.catalog.GetProducts(ctx, &catalogv1.GetProductsRequest{ProductIds: ids})
	if err != nil {
		return nil, err
	}
	if len(reply.Products) != len(ids) {
		return nil, status.Error(codes.Internal, "неполный ответ каталога")
	}
	for i, p := range reply.Products {
		if p.Id != ids[i] {
			return nil, status.Error(codes.Internal, "неожиданный ID товара")
		}
	}
	return reply.Products, nil
}

// @Summary Получить свою корзину с текущими ценами
// @Tags cart
// @Param X-Request-Id header string false "Печатные символы ASCII"
// @Security BearerAuth
// @Produce json
// @Success 200 {object} cartResponse
// @Failure 400,401,404,500,503,504 {object} errorResponse
// @Router /api/v1/cart [get]
func (g gateway) getCart(w http.ResponseWriter, r *http.Request, userID string) {
	ctx, cancel := rpcContext(r)
	defer cancel()
	cart, err := g.cart.GetCart(ctx, &cartv1.GetCartRequest{UserId: userID})
	if err != nil {
		writeRPCError(w, err)
		return
	}
	result := cartResponse{Items: make([]order.Item, len(cart.Items))}
	ids := make([]int64, len(cart.Items))
	for i, item := range cart.Items {
		ids[i] = item.ProductId
	}
	products, err := g.products(ctx, ids)
	if err != nil {
		writeRPCError(w, err)
		return
	}
	for i, p := range products {
		result.Items[i] = order.Item{Name: p.Name, Price: p.Price, Quantity: int(cart.Items[i].Quantity)}
	}
	writeJSON(w, http.StatusOK, result)
}

func productID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, "product_id"), 10, 64)
	if err != nil || id <= 0 {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "Некорректный ID", Code: "INVALID_ID"})
		return 0, false
	}
	return id, true
}

// @Summary Установить итоговое количество товара в корзине
// @Tags cart
// @Param X-Request-Id header string false "Печатные символы ASCII"
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param product_id path int true "ID товара" minimum(1)
// @Param input body quantityInput true "Количество"
// @Success 204 "Сохранено"
// @Failure 400,401,404,500,503,504 {object} errorResponse
// @Router /api/v1/cart/items/{product_id} [put]
func (g gateway) setItem(w http.ResponseWriter, r *http.Request, userID string) {
	id, ok := productID(w, r)
	if !ok {
		return
	}
	var input quantityInput
	if !decodeJSON(w, r, &input) {
		return
	}
	if input.Quantity <= 0 {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "Количество должно быть положительным", Code: "INVALID_QUANTITY"})
		return
	}
	ctx, cancel := rpcContext(r)
	defer cancel()
	_, err := g.products(ctx, []int64{id})
	if err != nil {
		writeRPCError(w, err)
		return
	}
	_, err = g.cart.SetItem(ctx, &cartv1.SetItemRequest{UserId: userID, ProductId: id, Quantity: input.Quantity})
	if err != nil {
		writeRPCError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// @Summary Удалить товар из своей корзины
// @Tags cart
// @Param X-Request-Id header string false "Печатные символы ASCII"
// @Security BearerAuth
// @Produce json
// @Param product_id path int true "ID товара" minimum(1)
// @Success 204 "Удалено или уже отсутствует"
// @Failure 400,401,500,503,504 {object} errorResponse
// @Router /api/v1/cart/items/{product_id} [delete]
func (g gateway) deleteItem(w http.ResponseWriter, r *http.Request, userID string) {
	id, ok := productID(w, r)
	if !ok {
		return
	}
	ctx, cancel := rpcContext(r)
	defer cancel()
	_, err := g.cart.DeleteItem(ctx, &cartv1.DeleteItemRequest{UserId: userID, ProductId: id})
	if err != nil {
		writeRPCError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
