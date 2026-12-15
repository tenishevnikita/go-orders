package memory

import (
	"context"
	"slices"

	"example.com/order-service/internal/order"
)

type OrderRepository struct {
	items  []order.Order
	nextID int64
}

func cloneOrder(o order.Order) order.Order {
	o.History = slices.Clone(o.History)
	o.Items = slices.Clone(o.Items)
	return o
}

func NewOrderRepository() *OrderRepository {
	return &OrderRepository{
		items:  make([]order.Order, 0),
		nextID: 1,
	}
}

func (r *OrderRepository) Create(_ context.Context, value order.Order) (order.Order, error) {
	value.ID = r.nextID
	r.items = append(r.items, cloneOrder(value))
	r.nextID++
	return value, nil
}

func (r *OrderRepository) GetByID(_ context.Context, id int64) (order.Order, error) {
	for _, o := range r.items {
		if o.ID == id {
			return cloneOrder(o), nil
		}
	}
	return order.Order{}, order.ErrOrderNotFound
}

func (r *OrderRepository) List(_ context.Context) ([]order.Order, error) {
	copyOrders := slices.Clone(r.items)

	for i := range copyOrders {
		copyOrders[i] = cloneOrder(copyOrders[i])
	}
	return copyOrders, nil
}

func (r *OrderRepository) Update(_ context.Context, value order.Order) (order.Order, error) {
	for i, o := range r.items {
		if o.ID == value.ID {
			r.items[i] = cloneOrder(value)
			return value, nil
		}
	}
	return order.Order{}, order.ErrOrderNotFound
}
