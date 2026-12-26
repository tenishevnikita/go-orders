package rpcserver

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	"example.com/order-service/internal/repository/postgres"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

func Run(register func(*grpc.Server, *pgxpool.Pool)) error {
	check := flag.Bool("healthcheck", false, "Проверить готовность gRPC-сервиса")
	flag.Parse()
	addr := os.Getenv("GRPC_ADDR")
	host, port, err := net.SplitHostPort(addr)
	if err != nil || port == "" {
		return errors.New("задайте GRPC_ADDR в формате хост:порт")
	}
	if *check {
		if host == "" {
			host = "127.0.0.1"
		}
		return checkHealth(net.JoinHostPort(host, port))
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	pool, err := postgres.OpenPool(ctx)
	if err != nil {
		return err
	}
	defer pool.Close()
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	server := grpc.NewServer(grpc.UnaryInterceptor(logCall))
	register(server, pool)
	readiness := health.NewServer()
	healthpb.RegisterHealthServer(server, readiness)
	slog.Info("Запуск gRPC-сервера", "address", listener.Addr())
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		select {
		case err := <-done:
			return err
		case <-ctx.Done():
		case <-ticker.C:
			readiness.SetServingStatus("", databaseStatus(ctx, pool))
		}
	}
	readiness.Shutdown()
	timer := time.AfterFunc(10*time.Second, server.Stop)
	defer timer.Stop()
	server.GracefulStop()
	return <-done
}

func databaseStatus(ctx context.Context, pool *pgxpool.Pool) healthpb.HealthCheckResponse_ServingStatus {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if pool.Ping(ctx) != nil {
		return healthpb.HealthCheckResponse_NOT_SERVING
	}
	return healthpb.HealthCheckResponse_SERVING
}

func checkHealth(addr string) error {
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return err
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	result, err := healthpb.NewHealthClient(conn).Check(ctx, &healthpb.HealthCheckRequest{})
	if err != nil {
		return err
	}
	if result.Status != healthpb.HealthCheckResponse_SERVING {
		return fmt.Errorf("сервис не готов: %s", result.Status)
	}
	return nil
}

func logCall(ctx context.Context, req any, info *grpc.UnaryServerInfo, next grpc.UnaryHandler) (any, error) {
	resp, err := next(ctx, req)
	if info.FullMethod != healthpb.Health_Check_FullMethodName {
		slog.Info("Вызов gRPC", "method", info.FullMethod, "request_id", metadata.ValueFromIncomingContext(ctx, "x-request-id"), "code", status.Code(err))
	}
	return resp, err
}

func DatabaseError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return status.FromContextError(ctx.Err()).Err()
	}
	slog.Error("Ошибка запроса PostgreSQL", "error", err)
	return status.Error(codes.Internal, "ошибка хранилища")
}
