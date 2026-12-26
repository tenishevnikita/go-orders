package order

import "context"

// Repository хранит заказы и историю их статусов.
type Repository interface {
	Create(ctx context.Context, value Order) (Order, error)
	GetByID(ctx context.Context, id int64) (Order, error)
	List(ctx context.Context) ([]Order, error)
	// UpdateStatus сохраняет событие, только если статус всё ещё совпадает с ожидаемым.
	UpdateStatus(ctx context.Context, id int64, expected Status, change StatusChange) error
}
