//go:build integration

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"example.com/order-service/internal/order"
	"example.com/order-service/internal/repository/postgres"
	"example.com/order-service/internal/service"
	"example.com/order-service/internal/testdb"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
)

func TestShutdown(t *testing.T) {
	t.Run("заказ сохранён", func(t *testing.T) {
		checkShutdown(t, os.Interrupt, false)
	})
	t.Run("время истекло", func(t *testing.T) {
		checkShutdown(t, syscall.SIGTERM, true)
	})
}

func startAPI(t *testing.T, ctx context.Context) (*exec.Cmd, string, *bytes.Buffer) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	address := listener.Addr().String()
	require.NoError(t, listener.Close())

	cmd := apiCommand(ctx, os.Getenv("TEST_DATABASE_URL"), address)
	var logs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &logs, &logs
	require.NoError(t, cmd.Start())
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			cmd.Process.Kill()
			cmd.Wait()
		}
	})
	waitForPort(t, address, true)
	return cmd, address, &logs
}

func createShutdownOrder(t *testing.T, ctx context.Context, pool *pgxpool.Pool) order.Order {
	t.Helper()
	repo := postgres.NewOrderRepository(pool)
	created, err := service.NewOrderService(repo).Create(ctx, order.CreateOrderInput{
		Items: []order.Item{{Name: "Чай", Quantity: 1, Price: 5000}},
	})
	require.NoError(t, err)
	testdb.CleanupOrder(t, pool, created.ID)
	return created
}

func TestShutdownBeforeDatabaseAccess(t *testing.T) {
	pool := testdb.ExclusivePool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	created := createShutdownOrder(t, ctx, pool)
	cmd, address, _ := startAPI(t, ctx)

	conn, err := net.DialTimeout("tcp", address, time.Second)
	require.NoError(t, err)
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	require.NoError(t, conn.SetDeadline(deadline))
	body := `{"status":"processing"}`
	// Ответ 100 подтверждает, что обработчик начал читать тело, но ещё не обратился к БД.
	_, err = fmt.Fprintf(conn, "PATCH /api/v1/orders/%d/status HTTP/1.1\r\nHost: %s\r\n"+
		"Content-Type: application/json\r\nExpect: 100-continue\r\nContent-Length: %d\r\n\r\n", created.ID, address, len(body))
	require.NoError(t, err)
	reader := bufio.NewReader(conn)
	ready, err := http.ReadResponse(reader, nil)
	require.NoError(t, err)
	ready.Body.Close()
	require.Equal(t, http.StatusContinue, ready.StatusCode)

	require.NoError(t, cmd.Process.Signal(os.Interrupt))
	waitForPort(t, address, false)
	_, err = fmt.Fprint(conn, body)
	require.NoError(t, err)
	resp, err := http.ReadResponse(reader, nil)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.NoError(t, cmd.Wait())
	saved, err := postgres.NewOrderRepository(pool).GetByID(ctx, created.ID)
	require.NoError(t, err)
	require.Equal(t, order.StatusProcessing, saved.Status)
	require.Len(t, saved.History, 2)
	require.Equal(t, order.StatusProcessing, saved.History[1].Status)
}

func checkShutdown(t *testing.T, signal os.Signal, timeout bool) {
	pool := testdb.ExclusivePool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	repo := postgres.NewOrderRepository(pool)
	created := createShutdownOrder(t, ctx, pool)
	before, err := repo.GetByID(ctx, created.ID)
	require.NoError(t, err)
	tx := testdb.LockOrder(t, ctx, pool, created.ID)
	blockerPID := tx.Conn().PgConn().PID()

	cmd, address, logs := startAPI(t, ctx)

	done := startPatch(t, ctx, address, created.ID)
	testdb.WaitForBlockedQuery(t, ctx, pool, blockerPID, true)
	started := time.Now()
	require.NoError(t, cmd.Process.Signal(signal))
	waitForPort(t, address, false)
	testdb.WaitForBlockedQuery(t, ctx, pool, blockerPID, true)
	if !timeout {
		require.NoError(t, tx.Rollback(ctx))
	}

	err = cmd.Wait()
	elapsed := time.Since(started)
	t.Logf("от сигнала %s до выхода процесса %s, код %d", signal, elapsed, cmd.ProcessState.ExitCode())
	response := <-done
	require.NoError(t, ctx.Err(), "сервер или клиент не завершились за отведённое время")
	require.Contains(t, logs.String(), "Остановка HTTP-сервера")
	if timeout {
		require.Error(t, err)
		require.Equal(t, 1, cmd.ProcessState.ExitCode())
		require.GreaterOrEqual(t, elapsed, time.Second)
		require.Contains(t, logs.String(), "context deadline exceeded")
		require.NotContains(t, logs.String(), "Сервер остановлен")
		require.Error(t, response.err)
		require.Zero(t, response.code, "клиент получил HTTP-ответ после обрыва соединения")
		testdb.WaitForBlockedQuery(t, ctx, pool, blockerPID, false)
		require.NoError(t, tx.Rollback(ctx))
	} else {
		require.NoError(t, err)
		require.Contains(t, logs.String(), "Сервер остановлен")
		require.NoError(t, response.err)
		require.Equal(t, http.StatusOK, response.code)
		require.Equal(t, created.ID, response.order.ID)
		require.Equal(t, order.StatusProcessing, response.order.Status)
	}

	saved, err := repo.GetByID(ctx, created.ID)
	require.NoError(t, err)
	if timeout {
		require.Equal(t, before, saved)
		return
	}
	require.Equal(t, order.StatusProcessing, saved.Status)
	require.Len(t, saved.History, 2)
	require.Equal(t, before.History[0], saved.History[0])
	require.Equal(t, order.StatusProcessing, saved.History[1].Status)
}

func waitForPort(t *testing.T, address string, open bool) {
	t.Helper()
	require.Eventually(t, func() bool {
		conn, err := net.DialTimeout("tcp", address, 100*time.Millisecond)
		if err != nil {
			return !open && errors.Is(err, syscall.ECONNREFUSED)
		}
		conn.Close()
		return open
	}, 3*time.Second, 10*time.Millisecond, "порт %s, ожидалось open=%t", address, open)
}

type patchResult struct {
	code  int
	order order.Order
	err   error
}

func startPatch(t *testing.T, ctx context.Context, address string, id int64) <-chan patchResult {
	t.Helper()
	url := fmt.Sprintf("http://%s/api/v1/orders/%d/status", address, id)
	body := `{"status":"processing"}` + strings.Repeat(" ", 1024)
	req, err := http.NewRequestWithContext(ctx, http.MethodPatch, url, strings.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")

	done := make(chan patchResult, 1)
	go func() {
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			done <- patchResult{err: err}
			return
		}
		defer resp.Body.Close()
		result := patchResult{code: resp.StatusCode}
		result.err = json.NewDecoder(resp.Body).Decode(&result.order)
		done <- result
	}()
	return done
}
