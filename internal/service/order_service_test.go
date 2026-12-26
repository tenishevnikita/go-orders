package service

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"testing"
	"time"

	"example.com/order-service/internal/order"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeRepository struct {
	orders    []order.Order
	updatedID int64
	expected  order.Status
	change    *order.StatusChange
	updateErr error
}

func (r *fakeRepository) Create(ctx context.Context, value order.Order) (order.Order, error) {
	return value, nil
}

func (r *fakeRepository) GetByID(_ context.Context, id int64) (order.Order, error) {
	for _, o := range r.orders {
		if o.ID == id {
			return o, nil
		}
	}
	return order.Order{}, order.ErrOrderNotFound
}

func (r *fakeRepository) List(_ context.Context) ([]order.Order, error) {
	return slices.Clone(r.orders), nil
}

func (r *fakeRepository) UpdateStatus(_ context.Context, id int64, expected order.Status, change order.StatusChange) error {
	r.updatedID = id
	r.expected = expected
	r.change = &change
	return r.updateErr
}

func TestCreateOrder(t *testing.T) {
	tests := []struct {
		name      string
		items     []order.Item
		wantPrice int64
		wantErr   error
	}{
		{
			name: "Заказ из одного товара",
			items: []order.Item{
				{Name: "Пицца", Quantity: 3, Price: 700},
			},
			wantPrice: 2100,
		},
		{
			name: "Заказ из нескольких товаров",
			items: []order.Item{
				{Name: "Пицца", Quantity: 3, Price: 700},
				{Name: "Кола", Quantity: 2, Price: 100},
			},
			wantPrice: 2300,
		},
		{
			name: "Сумма ровно на границе int64",
			items: []order.Item{
				{Name: "Пицца", Quantity: 2, Price: math.MaxInt64 / 2},
				{Name: "Кола", Quantity: 1, Price: 1},
			},
			wantPrice: math.MaxInt64,
		},
		{
			name: "Переполнение при умножении цены на количество",
			items: []order.Item{
				{Name: "Пицца", Quantity: 2, Price: math.MaxInt64/2 + 1},
			},
			wantErr: order.ErrInvalidOrder,
		},
		{
			name: "Переполнение при сложении стоимости позиций",
			items: []order.Item{
				{Name: "Пицца", Quantity: 1, Price: math.MaxInt64},
				{Name: "Кола", Quantity: 1, Price: 1},
			},
			wantErr: order.ErrInvalidOrder,
		},
		{
			name: "Корректные и некорректные товары",
			items: []order.Item{
				{Name: "Пицца", Quantity: 3, Price: 700},
				{Name: "Кола", Quantity: 0, Price: 100},
			},
			wantErr: order.ErrInvalidOrder,
		},
		{
			name:    "Пустой список товаров",
			items:   []order.Item{},
			wantErr: order.ErrInvalidOrder,
		},
		{
			name: "Пустое название",
			items: []order.Item{
				{Name: "", Quantity: 1, Price: 500},
			},
			wantErr: order.ErrInvalidOrder,
		},
		{
			name: "Нулевой символ в названии",
			items: []order.Item{
				{Name: "Ча\x00й", Quantity: 1, Price: 500},
			},
			wantErr: order.ErrInvalidOrder,
		},
		{
			name: "Нулевое количество",
			items: []order.Item{
				{Name: "Пицца", Quantity: 0, Price: 500},
			},
			wantErr: order.ErrInvalidOrder,
		},
		{
			name: "Отрицательное количество",
			items: []order.Item{
				{Name: "Пицца", Quantity: -10, Price: 500},
			},
			wantErr: order.ErrInvalidOrder,
		},
		{
			name: "Нулевая цена",
			items: []order.Item{
				{Name: "Пицца", Quantity: 2, Price: 0},
			},
			wantErr: order.ErrInvalidOrder,
		},
		{
			name: "Отрицательная цена",
			items: []order.Item{
				{Name: "Пицца", Quantity: 2, Price: -400},
			},
			wantErr: order.ErrInvalidOrder,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &fakeRepository{}
			s := NewOrderService(repo)
			s.now = func() time.Time { return time.Unix(100, 456789123) }

			input := order.CreateOrderInput{
				Items: tt.items,
			}

			result, err := s.Create(context.Background(), input)

			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
				return
			}

			require.NoError(t, err)
			assert.Equal(t, tt.wantPrice, result.TotalPrice)
			assert.Equal(t, order.StatusNew, result.Status)

			assert.Equal(t, tt.items, result.Items)
			assert.Equal(t, time.Unix(100, 456789000), result.CreatedAt)

			require.Len(t, result.History, 1)
			assert.Equal(t, order.StatusNew, result.History[0].Status)
			assert.Equal(t, result.CreatedAt, result.History[0].ChangedAt)
		})
	}
}

func TestGetByID(t *testing.T) {
	existingOrder := order.Order{ID: 42, Status: order.StatusProcessing, TotalPrice: 2300}
	tests := []struct {
		name    string
		id      int64
		want    order.Order
		wantErr error
	}{
		{name: "Существующий заказ", id: 42, want: existingOrder},
		{name: "Несуществующий заказ", id: 99, wantErr: order.ErrOrderNotFound},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &fakeRepository{
				orders: []order.Order{
					{ID: 1, Status: order.StatusNew, TotalPrice: 700},
					existingOrder,
				},
			}
			s := NewOrderService(repo)

			result, err := s.GetByID(context.Background(), tt.id)

			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
				return
			}

			require.NoError(t, err)
			assert.Equal(t, tt.want, result)
		})
	}
}

func TestList(t *testing.T) {
	tests := []struct {
		name   string
		orders []order.Order
	}{
		{name: "Пустой список заказов", orders: []order.Order{}},
		{
			name: "Один заказ",
			orders: []order.Order{
				{ID: 1, Status: order.StatusNew, TotalPrice: 700},
			},
		},
		{
			name: "Несколько заказов в порядке репозитория",
			orders: []order.Order{
				{ID: 42, Status: order.StatusProcessing, TotalPrice: 2300},
				{ID: 7, Status: order.StatusNew, TotalPrice: 700},
				{ID: 15, Status: order.StatusCompleted, TotalPrice: 1500},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &fakeRepository{orders: tt.orders}
			s := NewOrderService(repo)

			result, err := s.List(context.Background())

			require.NoError(t, err)
			assert.Equal(t, tt.orders, result)
		})
	}
}

func TestUpdateStatus(t *testing.T) {
	t.Run("Ошибка записи статуса", func(t *testing.T) {
		repo := &fakeRepository{
			orders:    []order.Order{{ID: 42, Status: order.StatusNew}},
			updateErr: errors.New("ошибка записи"),
		}
		_, err := NewOrderService(repo).UpdateStatus(context.Background(), 42, order.StatusProcessing)
		require.ErrorIs(t, err, repo.updateErr)
	})

	tests := []struct {
		id      int64
		from    order.Status
		to      order.Status
		wantErr error
	}{
		{42, order.StatusNew, order.StatusNew, order.ErrInvalidStatusTransition},
		{42, order.StatusNew, order.StatusProcessing, nil},
		{42, order.StatusNew, order.StatusCompleted, order.ErrInvalidStatusTransition},
		{42, order.StatusNew, order.StatusCancelled, nil},

		{42, order.StatusProcessing, order.StatusNew, order.ErrInvalidStatusTransition},
		{42, order.StatusProcessing, order.StatusProcessing, order.ErrInvalidStatusTransition},
		{42, order.StatusProcessing, order.StatusCompleted, nil},
		{42, order.StatusProcessing, order.StatusCancelled, nil},

		{42, order.StatusCompleted, order.StatusNew, order.ErrInvalidStatusTransition},
		{42, order.StatusCompleted, order.StatusProcessing, order.ErrInvalidStatusTransition},
		{42, order.StatusCompleted, order.StatusCompleted, order.ErrInvalidStatusTransition},
		{42, order.StatusCompleted, order.StatusCancelled, order.ErrInvalidStatusTransition},

		{42, order.StatusCancelled, order.StatusNew, order.ErrInvalidStatusTransition},
		{42, order.StatusCancelled, order.StatusProcessing, order.ErrInvalidStatusTransition},
		{42, order.StatusCancelled, order.StatusCompleted, order.ErrInvalidStatusTransition},
		{42, order.StatusCancelled, order.StatusCancelled, order.ErrInvalidStatusTransition},

		{42, order.StatusNew, "unknown", order.ErrInvalidStatus},
		{99, order.StatusNew, order.StatusProcessing, order.ErrOrderNotFound},
	}

	for _, tt := range tests {
		name := fmt.Sprintf("Заказ %d: %s → %s", tt.id, tt.from, tt.to)
		t.Run(name, func(t *testing.T) {
			previous := order.StatusChange{Status: tt.from, ChangedAt: time.Unix(100, 0)}
			repo := &fakeRepository{
				orders: []order.Order{
					{ID: 42, Status: tt.from, History: []order.StatusChange{previous}},
				},
			}
			s := NewOrderService(repo)

			result, err := s.UpdateStatus(context.Background(), tt.id, tt.to)

			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
				assert.Nil(t, repo.change)
				assert.Equal(t, []order.StatusChange{previous}, repo.orders[0].History)
				return
			}

			require.NoError(t, err)
			require.NotNil(t, repo.change)
			assert.Equal(t, tt.id, repo.updatedID)
			assert.Equal(t, tt.from, repo.expected)
			assert.Equal(t, tt.id, result.ID)
			assert.Equal(t, tt.to, result.Status)
			require.Len(t, result.History, 2)
			assert.Equal(t, *repo.change, result.History[1])
			assert.Equal(t, previous, result.History[0])
			assert.Equal(t, tt.to, result.History[1].Status)
			assert.True(t, result.History[1].ChangedAt.After(previous.ChangedAt))
			assert.Zero(t, repo.change.ChangedAt.Nanosecond()%1000)
		})
	}
}

func TestHistory(t *testing.T) {
	start := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	created := order.StatusChange{Status: order.StatusNew, ChangedAt: start}
	processing := order.StatusChange{Status: order.StatusProcessing, ChangedAt: start.Add(5 * time.Minute)}
	completed := order.StatusChange{Status: order.StatusCompleted, ChangedAt: start.Add(15 * time.Minute)}

	tests := []struct {
		name    string
		id      int64
		want    []order.StatusChange
		wantErr error
	}{
		{name: "Новый заказ", id: 1, want: []order.StatusChange{created}},
		{name: "История в хронологическом порядке", id: 2, want: []order.StatusChange{created, processing, completed}},
		{name: "Несуществующий заказ", id: 99, wantErr: order.ErrOrderNotFound},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &fakeRepository{
				orders: []order.Order{
					{ID: 1, Status: order.StatusNew, History: []order.StatusChange{created}},
					{ID: 2, Status: order.StatusCompleted, History: []order.StatusChange{created, processing, completed}},
				},
			}
			s := NewOrderService(repo)

			result, err := s.History(context.Background(), tt.id)

			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
				return
			}

			require.NoError(t, err)
			assert.Equal(t, tt.want, result)
		})
	}
}
