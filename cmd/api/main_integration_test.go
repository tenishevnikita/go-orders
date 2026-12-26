//go:build integration

package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

func TestMain(m *testing.M) {
	// В дочернем процессе main может вызвать os.Exit, не прерывая тесты.
	if len(os.Args) == 2 && os.Args[1] == "run-api" {
		shutdownTimeout = time.Second
		main()
		return
	}
	os.Exit(m.Run())
}

func apiCommand(ctx context.Context, dbURL, address string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, os.Args[0], "run-api")
	var key [32]byte
	rand.Read(key[:])
	cmd.Env = append(os.Environ(), "DATABASE_URL="+dbURL, "HTTP_ADDR="+address,
		"JWT_SECRET="+hex.EncodeToString(key[:]), "CATALOG_ADDR=127.0.0.1:50051", "CART_ADDR=127.0.0.1:50052")
	return cmd
}

func TestStartupErrors(t *testing.T) {
	dbURL := os.Getenv("TEST_DATABASE_URL")
	require.NotEmpty(t, dbURL, "для интеграционных тестов задайте TEST_DATABASE_URL")
	cfg, err := pgx.ParseConfig(dbURL)
	if err != nil || cfg.Database != "orders_test" {
		t.Fatal("TEST_DATABASE_URL должен указывать на orders_test")
	}

	occupied, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer occupied.Close()
	address := occupied.Addr().String()

	unavailable, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	badURL := "postgres://orders:test-password@" + unavailable.Addr().String() + "/orders_test?sslmode=disable"
	require.NoError(t, unavailable.Close())

	for _, tc := range []struct {
		name     string
		url      string
		override string
		wantErr  string
	}{
		{"нет DATABASE_URL", "", "", "не задана переменная DATABASE_URL"},
		{"БД недоступна", badURL, "", "не удалось подключиться к PostgreSQL"},
		{"нет ключа", dbURL, "JWT_SECRET=", "JWT_SECRET"},
		{"нет адреса каталога", dbURL, "CATALOG_ADDR=", "CATALOG_ADDR"},
		{"некорректный адрес корзины", dbURL, "CART_ADDR=cart:0", "CART_ADDR"},
		{"порт занят", dbURL, "", syscall.EADDRINUSE.Error()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 7*time.Second)
			defer cancel()
			cmd := apiCommand(ctx, tc.url, address)
			if tc.override != "" {
				cmd.Env = append(cmd.Env, tc.override)
			}
			output, err := cmd.CombinedOutput()
			require.NoError(t, ctx.Err(), "сервер не завершился сам при ошибке запуска")
			var exitErr *exec.ExitError
			require.ErrorAs(t, err, &exitErr)
			require.Equal(t, 1, exitErr.ExitCode())

			logs := string(output)
			if strings.Contains(logs, "test-password") || (cfg.Password != "" && strings.Contains(logs, cfg.Password)) {
				t.Fatal("пароль попал в лог сервера")
			}
			require.Contains(t, logs, "Ошибка работы сервера")
			require.Contains(t, logs, tc.wantErr)
			require.NotContains(t, logs, "Сервер остановлен")
			if tc.url != dbURL || tc.override != "" {
				require.NotContains(t, logs, "Запуск HTTP-сервера")
			}
		})
	}
}
