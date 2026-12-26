package handler_test

import (
	"context"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"example.com/order-service/internal/auth"
	cartv1 "example.com/order-service/internal/gen/cart/v1"
	catalogv1 "example.com/order-service/internal/gen/catalog/v1"
	"example.com/order-service/internal/handler"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

func checkRPC(t *testing.T, ctx context.Context) string {
	t.Helper()
	require.NoError(t, ctx.Err())
	deadline, ok := ctx.Deadline()
	require.True(t, ok)
	remaining := time.Until(deadline)
	require.Positive(t, remaining)
	require.LessOrEqual(t, remaining, 3*time.Second)
	md, ok := metadata.FromOutgoingContext(ctx)
	require.True(t, ok)
	ids := md.Get("x-request-id")
	require.Len(t, ids, 1)
	require.NotEmpty(t, ids[0])
	return ids[0]
}

type catalogStub struct {
	t         *testing.T
	err       error
	requests  [][]int64
	requestID string
}

func (c *catalogStub) ListProducts(ctx context.Context, _ *emptypb.Empty, _ ...grpc.CallOption) (*catalogv1.Products, error) {
	c.requestID = checkRPC(c.t, ctx)
	return &catalogv1.Products{Products: []*catalogv1.Product{{Id: 1, Name: "Сок", Price: 100}}}, nil
}

func (c *catalogStub) GetProducts(ctx context.Context, in *catalogv1.GetProductsRequest, _ ...grpc.CallOption) (*catalogv1.Products, error) {
	c.requestID = checkRPC(c.t, ctx)
	c.requests = append(c.requests, in.ProductIds)
	if c.err != nil {
		return nil, c.err
	}
	result := new(catalogv1.Products)
	for _, id := range in.ProductIds {
		result.Products = append(result.Products, &catalogv1.Product{Id: id, Name: "Сок", Price: id * 100})
	}
	return result, nil
}

type cartStub struct {
	t         *testing.T
	requestID string
	reads     []string
	writes    []*cartv1.SetItemRequest
	deletes   []*cartv1.DeleteItemRequest
}

func (c *cartStub) GetCart(ctx context.Context, in *cartv1.GetCartRequest, _ ...grpc.CallOption) (*cartv1.Cart, error) {
	c.requestID = checkRPC(c.t, ctx)
	c.reads = append(c.reads, in.UserId)
	return &cartv1.Cart{Items: []*cartv1.Item{{ProductId: 1, Quantity: 3}, {ProductId: 2, Quantity: 4}}}, nil
}

func (c *cartStub) SetItem(ctx context.Context, in *cartv1.SetItemRequest, _ ...grpc.CallOption) (*emptypb.Empty, error) {
	checkRPC(c.t, ctx)
	c.writes = append(c.writes, in)
	return &emptypb.Empty{}, nil
}

func (c *cartStub) DeleteItem(ctx context.Context, in *cartv1.DeleteItemRequest, _ ...grpc.CallOption) (*emptypb.Empty, error) {
	checkRPC(c.t, ctx)
	c.deletes = append(c.deletes, in)
	return &emptypb.Empty{}, nil
}

func TestGateway(t *testing.T) {
	tokens, err := auth.New(strings.Repeat("x", 32))
	require.NoError(t, err)
	token, err := tokens.Issue("alice")
	require.NoError(t, err)
	catalog, cart := &catalogStub{t: t}, &cartStub{t: t}
	router := handler.NewRouter(&stubService{}, slog.Default())
	handler.RegisterExtensions(router, catalog, cart, tokens)
	request := func(method, path, body, requestID string, authorized bool, want int) string {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
		if requestID != "" {
			req.Header.Set("X-Request-Id", requestID)
		}
		if authorized {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		require.Equal(t, want, rec.Code, rec.Body.String())
		return rec.Body.String()
	}
	const item = "/cart/items/1"
	const valid = `{"quantity":2}`
	for _, id := range []string{"заказ-1", "a\tb", "a\x7f"} {
		for _, path := range []string{"/catalog", "/cart"} {
			body := request("GET", path, "", id, true, 400)
			require.Contains(t, body, "INVALID_REQUEST_ID")
		}
	}
	require.Empty(t, catalog.requestID)
	require.Empty(t, cart.requestID)
	request("GET", "/cart", "", "", false, 401)
	request("DELETE", item, "", "", false, 401)
	request("PUT", item, valid, "", false, 401)
	request("PUT", "/cart/items/0", valid, "", true, 400)
	request("PUT", item, `{"quantity":-1}`, "", true, 400)
	request("PUT", item, `{"quantity":0}`, "", true, 400)
	request("PUT", item, `{"quantity":2147483648}`, "", true, 400)
	request("PUT", item, valid+valid, "", true, 400)
	require.Empty(t, catalog.requests)
	require.Empty(t, cart.reads)
	for _, tc := range []struct {
		code codes.Code
		http int
		name string
	}{
		{codes.NotFound, 404, "PRODUCT_NOT_FOUND"}, {codes.Unavailable, 503, "SERVICE_UNAVAILABLE"},
		{codes.DeadlineExceeded, 504, "SERVICE_TIMEOUT"}, {codes.Internal, 500, "INTERNAL_ERROR"},
	} {
		catalog.err = status.Error(tc.code, "SQL details")
		for _, body := range []string{request("PUT", item, valid, "", true, tc.http), request("GET", "/cart", "", "", true, tc.http)} {
			require.NotContains(t, body, "SQL details")
			require.Contains(t, body, tc.name)
		}
	}
	require.Empty(t, cart.writes)
	catalog.err = nil
	request("PUT", item, `{"quantity":2,"user_id":"bob","price":1}`, "", true, 204)
	require.Len(t, cart.writes, 1)
	require.Equal(t, "alice", cart.writes[0].UserId)
	require.Equal(t, int32(2), cart.writes[0].Quantity)
	request("PUT", item, `{"quantity":1}`, "", true, 204)
	request("PUT", item, `{"quantity":2147483647}`, "", true, 204)
	require.Len(t, cart.writes, 3)
	require.Equal(t, int32(1), cart.writes[1].Quantity)
	require.Equal(t, int32(2147483647), cart.writes[2].Quantity)
	request("DELETE", item, "", "", true, 204)
	require.Len(t, cart.deletes, 1)
	require.Equal(t, "alice", cart.deletes[0].UserId)
	require.Equal(t, int64(1), cart.deletes[0].ProductId)
	body := request("GET", "/catalog", "", "", false, 200)
	require.JSONEq(t, `[{"id":1,"name":"Сок","price":100}]`, body)
	generatedID := catalog.requestID
	request("GET", "/catalog", "", "", false, 200)
	require.NotEqual(t, generatedID, catalog.requestID)
	catalog.requests = nil
	cart.reads = nil
	body = request("GET", "/cart?user_id=bob", "", "cart-demo", true, 200)
	require.JSONEq(t, `{"items":[{"name":"Сок","quantity":3,"price":100},{"name":"Сок","quantity":4,"price":200}]}`, body)
	require.Equal(t, []string{"alice"}, cart.reads)
	require.Equal(t, [][]int64{{1, 2}}, catalog.requests)
	require.Equal(t, "cart-demo", cart.requestID)
	require.Equal(t, "cart-demo", catalog.requestID)
}
