package postgres

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const connectTimeout = 5 * time.Second

// OpenPool проверяет подключение к PostgreSQL. Пул закрывает вызывающий код.
func OpenPool(ctx context.Context) (*pgxpool.Pool, error) {
	url := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if url == "" {
		return nil, errors.New("не задана переменная DATABASE_URL")
	}

	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		// Ошибка разбора может содержать строку подключения с паролем.
		return nil, errors.New("неверный формат DATABASE_URL")
	}
	cfg.MaxConns = 10
	cfg.ConnConfig.ConnectTimeout = connectTimeout

	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, errors.New("не удалось создать пул соединений PostgreSQL")
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		if ctx.Err() != nil {
			return nil, fmt.Errorf("проверка подключения к PostgreSQL: %w", ctx.Err())
		}
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) {
			return nil, fmt.Errorf("PostgreSQL отклонил подключение (SQLSTATE %s)", pgErr.Code)
		}
		return nil, errors.New("не удалось подключиться к PostgreSQL: проверьте адрес и доступность сервера")
	}
	return pool, nil
}
