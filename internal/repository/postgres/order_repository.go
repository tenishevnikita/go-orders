package postgres

import (
	"context"
	"errors"
	"fmt"

	"example.com/order-service/internal/order"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type OrderRepository struct {
	pool *pgxpool.Pool
}

func NewOrderRepository(pool *pgxpool.Pool) *OrderRepository {
	return &OrderRepository{pool: pool}
}

func (r *OrderRepository) Create(ctx context.Context, value order.Order) (order.Order, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return order.Order{}, fmt.Errorf("начать транзакцию создания заказа: %w", err)
	}
	// После успешного Commit транзакция уже закрыта, и откат ничего не изменит.
	defer tx.Rollback(ctx)

	err = tx.QueryRow(ctx, `
		INSERT INTO orders (status, total_price, created_at)
		VALUES ($1, $2, $3)
		RETURNING id`, value.Status, value.TotalPrice, value.CreatedAt).Scan(&value.ID)
	if err != nil {
		return order.Order{}, fmt.Errorf("сохранить заказ: %w", err)
	}

	for i, item := range value.Items {
		position := i + 1
		_, err = tx.Exec(ctx, `
			INSERT INTO order_items (order_id, position, name, quantity, price)
			VALUES ($1, $2, $3, $4, $5)`, value.ID, position, item.Name, item.Quantity, item.Price)
		if err != nil {
			return order.Order{}, fmt.Errorf("сохранить позицию %d: %w", position, err)
		}
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO order_status_history (order_id, status, changed_at)
		VALUES ($1, $2, $3)`, value.ID, value.Status, value.CreatedAt)
	if err != nil {
		return order.Order{}, fmt.Errorf("сохранить начальный статус заказа: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return order.Order{}, fmt.Errorf("зафиксировать создание заказа: %w", err)
	}
	return value, nil
}

// pgx сопоставляет поля ROW с полями структур Item и StatusChange по порядку.
const selectOrdersWithItems = `
	SELECT o.id, o.status, o.total_price, o.created_at,
	       ARRAY(
	           SELECT ROW(i.name, i.quantity, i.price)
	           FROM order_items i
	           WHERE i.order_id = o.id
	           ORDER BY i.position
	       ) AS items`

func (r *OrderRepository) GetByID(ctx context.Context, id int64) (order.Order, error) {
	// Один запрос читает текущий статус и историю из одного снимка базы.
	const query = selectOrdersWithItems + `,
	       ARRAY(
	           SELECT ROW(h.status, h.changed_at)
	           FROM order_status_history h
	           WHERE h.order_id = o.id
	           ORDER BY h.id
	       ) AS history
	FROM orders o
	WHERE o.id = $1`

	var value order.Order
	err := r.pool.QueryRow(ctx, query, id).Scan(
		&value.ID, &value.Status, &value.TotalPrice, &value.CreatedAt, &value.Items, &value.History,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return order.Order{}, order.ErrOrderNotFound
	}
	if err != nil {
		return order.Order{}, fmt.Errorf("прочитать заказ %d: %w", id, err)
	}
	return value, nil
}

func (r *OrderRepository) List(ctx context.Context) ([]order.Order, error) {
	const query = selectOrdersWithItems + `
	FROM orders o
	ORDER BY o.created_at, o.id`

	rows, err := r.pool.Query(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("запросить список заказов: %w", err)
	}
	orders, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (order.Order, error) {
		var value order.Order
		err := row.Scan(&value.ID, &value.Status, &value.TotalPrice, &value.CreatedAt, &value.Items)
		return value, err
	})
	if err != nil {
		return nil, fmt.Errorf("прочитать список заказов: %w", err)
	}
	return orders, nil
}

func (r *OrderRepository) UpdateStatus(ctx context.Context, id int64, expected order.Status, change order.StatusChange) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("начать транзакцию смены статуса: %w", err)
	}
	defer tx.Rollback(ctx)

	result, err := tx.Exec(ctx, `
		UPDATE orders SET status = $3
		WHERE id = $1 AND status = $2`, id, expected, change.Status)
	if err != nil {
		return fmt.Errorf("изменить статус заказа %d: %w", id, err)
	}
	// Сервис уже прочитал заказ. Если строка не обновилась, статус успел измениться.
	if result.RowsAffected() == 0 {
		return order.ErrInvalidStatusTransition
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO order_status_history (order_id, status, changed_at)
		VALUES ($1, $2, $3)`, id, change.Status, change.ChangedAt)
	if err != nil {
		return fmt.Errorf("записать историю заказа %d: %w", id, err)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("зафиксировать смену статуса заказа %d: %w", id, err)
	}
	return nil
}
