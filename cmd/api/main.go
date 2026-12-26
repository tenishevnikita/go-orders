package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"example.com/order-service/internal/auth"
	cartv1 "example.com/order-service/internal/gen/cart/v1"
	catalogv1 "example.com/order-service/internal/gen/catalog/v1"
	"example.com/order-service/internal/handler"
	"example.com/order-service/internal/repository/postgres"
	"example.com/order-service/internal/service"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

var shutdownTimeout = 10 * time.Second

// @title Order Service API
// @version 1.0
// @description API для создания заказов и управления их статусами.
// @BasePath /
// @securityDefinitions.apikey BearerAuth
// @in header
// @name Authorization
// @description Введите Bearer, пробел и JWT, выпущенный командой cmd/token.
func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(logger); err != nil {
		logger.Error("Ошибка работы сервера", slog.String("error", err.Error()))
		os.Exit(1)
	}
	logger.Info("Сервер остановлен")
}

func run(logger *slog.Logger) error {
	pool, err := postgres.OpenPool(context.Background())
	if err != nil {
		return err
	}
	defer pool.Close()

	tokens, err := auth.New(os.Getenv("JWT_SECRET"))
	if err != nil {
		return err
	}
	catalog, err := grpcClient("CATALOG_ADDR")
	if err != nil {
		return err
	}
	defer catalog.Close()
	cart, err := grpcClient("CART_ADDR")
	if err != nil {
		return err
	}
	defer cart.Close()

	repository := postgres.NewOrderRepository(pool)
	orderService := service.NewOrderService(repository)
	router := handler.NewRouter(orderService, logger)
	handler.RegisterExtensions(router, catalogv1.NewCatalogServiceClient(catalog), cartv1.NewCartServiceClient(cart), tokens)

	requestCtx, cancelRequests := context.WithCancel(context.Background())
	defer cancelRequests()
	server := &http.Server{
		Addr:        envOrDefault("HTTP_ADDR", ":8080"),
		Handler:     router,
		BaseContext: func(net.Listener) context.Context { return requestCtx },
	}

	signalCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	logger.Info("Запуск HTTP-сервера", slog.String("address", server.Addr))
	serveErr := make(chan error, 1)
	go func() {
		serveErr <- server.ListenAndServe()
	}()

	select {
	case err := <-serveErr:
		return err
	case <-signalCtx.Done():
	}

	logger.Info("Остановка HTTP-сервера", slog.String("timeout", shutdownTimeout.String()))
	// signalCtx уже отменён, а активным запросам нужно время на завершение.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			// Прерываем SQL явно, даже если обработчик ещё не заметил разрыв соединения.
			cancelRequests()
			closeErr := server.Close()
			return fmt.Errorf("превышен лимит остановки HTTP-сервера (%s): %w", shutdownTimeout, errors.Join(err, closeErr))
		}
		return fmt.Errorf("остановка HTTP-сервера: %w", err)
	}
	if err := <-serveErr; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func grpcClient(key string) (*grpc.ClientConn, error) {
	addr := os.Getenv(key)
	host, port, err := net.SplitHostPort(addr)
	n, portErr := strconv.ParseUint(port, 10, 16)
	if err != nil || host == "" || portErr != nil || n == 0 {
		return nil, fmt.Errorf("задайте %s в формате хост:порт", key)
	}
	return grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
}

func envOrDefault(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
