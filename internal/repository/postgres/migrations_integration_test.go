//go:build integration

package postgres_test

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"testing"
	"time"

	"example.com/order-service/internal/testdb"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
)

func migrationDatabase(t *testing.T, ctx context.Context) (*pgx.Conn, string) {
	t.Helper()
	pool := testdb.Open(t)
	dsn, err := url.Parse(os.Getenv("TEST_DATABASE_URL"))
	require.True(t, err == nil && (dsn.Scheme == "postgres" || dsn.Scheme == "postgresql"),
		"для проверки миграций нужен PostgreSQL URL")
	name := fmt.Sprintf("orders_migrations_%d", time.Now().UnixNano())
	_, err = pool.Exec(ctx, "CREATE DATABASE "+name+" TEMPLATE template0")
	require.NoError(t, err)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, err := pool.Exec(ctx, "DROP DATABASE "+name)
		require.NoError(t, err)
	})

	dsn.Path = "/" + name
	conn, err := pgx.Connect(ctx, dsn.String())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close(context.Background())) })
	var database string
	require.NoError(t, conn.QueryRow(ctx, "SELECT current_database()").Scan(&database))
	require.Equal(t, name, database)
	return conn, dsn.String()
}

func TestMigrations(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	conn, dsn := migrationDatabase(t, ctx)
	goose := func(command string) {
		t.Helper()
		cmd := exec.CommandContext(ctx, "goose", "-env=none", "-dir", "../../../migrations", command)
		cmd.Env = append(os.Environ(), "GOOSE_DRIVER=postgres", "GOOSE_DBSTRING="+dsn)
		output, err := cmd.CombinedOutput()
		require.NoErrorf(t, err, "goose %s: %s", command, output)
	}
	checkTables := func(present bool) {
		t.Helper()
		for _, table := range []string{"orders", "order_items", "order_status_history"} {
			var exists bool
			err := conn.QueryRow(ctx, "SELECT to_regclass($1) IS NOT NULL", table).Scan(&exists)
			require.NoError(t, err)
			require.Equal(t, present, exists, table)
		}
	}

	checkTables(false)
	goose("up")
	checkTables(true)
	checkOrderIndexes(t, ctx, conn)

	_, err := conn.Exec(ctx, `
		INSERT INTO orders (id, status, total_price, created_at) VALUES (1, 'new', 100, now());
		INSERT INTO order_items (order_id, position, name, quantity, price) VALUES (1, 1, 'Чай', 2, 50);
		INSERT INTO order_status_history (order_id, status, changed_at) VALUES (1, 'new', now())`)
	require.NoError(t, err)

	for _, tt := range []struct{ query, code string }{
		{`INSERT INTO order_items (order_id, position, name, quantity, price) VALUES (2, 1, 'Чай', 2, 50)`, "23503"},
		{`INSERT INTO order_status_history (order_id, status, changed_at) VALUES (2, 'new', now())`, "23503"},
		{`INSERT INTO order_items (order_id, position, name, quantity, price) VALUES (1, 2, 'Чай', 2, 0)`, "23514"},
	} {
		_, err := conn.Exec(ctx, tt.query)
		var pgErr *pgconn.PgError
		require.ErrorAs(t, err, &pgErr, tt.query)
		require.Equal(t, tt.code, pgErr.Code, tt.query)
	}

	goose("up")
	var count int
	err = conn.QueryRow(ctx, `
		SELECT count(*) FROM orders o
		JOIN order_items i ON i.order_id = o.id
		JOIN order_status_history h ON h.order_id = o.id
		WHERE o.id = 1 AND o.total_price = 100 AND i.name = 'Чай'
		  AND i.quantity = 2 AND i.price = 50 AND h.status = 'new'`).Scan(&count)
	require.NoError(t, err)
	require.Equal(t, 1, count)

	goose("down")
	checkTables(false)
	goose("up")
	checkTables(true)
}

func checkOrderIndexes(t *testing.T, ctx context.Context, conn *pgx.Conn) {
	t.Helper()
	for _, tt := range []struct {
		table   string
		primary bool
		columns []string
	}{
		{"orders", true, []string{"id"}},
		{"order_items", true, []string{"order_id", "position"}},
		{"order_status_history", true, []string{"id"}},
		{"order_status_history", false, []string{"order_id", "id"}},
	} {
		var found bool
		err := conn.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM pg_index i
				JOIN pg_class c ON c.oid = i.indexrelid
				JOIN pg_am am ON am.oid = c.relam
				WHERE i.indrelid = $1::regclass AND i.indisprimary = $2
				  AND i.indisvalid AND i.indpred IS NULL AND am.amname = 'btree'
				  AND ARRAY(
					SELECT a.attname::text
					FROM unnest(i.indkey) WITH ORDINALITY AS k(num, pos)
					LEFT JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = k.num
					WHERE k.pos <= i.indnkeyatts ORDER BY k.pos
				  ) = $3::text[]
			)`, tt.table, tt.primary, tt.columns).Scan(&found)
		require.NoError(t, err, tt.table)
		require.True(t, found, "нет подходящего индекса %s %v", tt.table, tt.columns)
	}
}
