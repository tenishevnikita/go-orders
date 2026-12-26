package service

import (
	"context"
	"math"
	"slices"
	"strings"
	"time"

	"example.com/order-service/internal/order"
)

type OrderService struct {
	repository order.Repository
	now        func() time.Time
}

func NewOrderService(repository order.Repository) *OrderService {
	return &OrderService{repository: repository, now: time.Now}
}

// PostgreSQL хранит время с точностью до микросекунд.
func (s *OrderService) eventTime() time.Time {
	return s.now().Truncate(time.Microsecond)
}

func (s *OrderService) Create(ctx context.Context, input order.CreateOrderInput) (order.Order, error) {
	if len(input.Items) == 0 {
		return order.Order{}, order.ErrInvalidOrder
	}

	var totalPrice int64

	for _, item := range input.Items {
		if item.Name == "" || strings.ContainsRune(item.Name, '\x00') || item.Price <= 0 || item.Quantity <= 0 {
			return order.Order{}, order.ErrInvalidOrder
		}
		quantity := int64(item.Quantity)
		if item.Price > (math.MaxInt64-totalPrice)/quantity {
			return order.Order{}, order.ErrInvalidOrder
		}
		totalPrice += item.Price * quantity
	}

	now := s.eventTime()

	history := []order.StatusChange{
		{Status: order.StatusNew, ChangedAt: now},
	}

	newOrder := order.Order{
		Items:      input.Items,
		TotalPrice: totalPrice,
		Status:     order.StatusNew,
		CreatedAt:  now,
		History:    history,
	}

	return s.repository.Create(ctx, newOrder)
}

func (s *OrderService) GetByID(ctx context.Context, id int64) (order.Order, error) {
	return s.repository.GetByID(ctx, id)
}

func (s *OrderService) List(ctx context.Context) ([]order.Order, error) {
	return s.repository.List(ctx)
}

func isValidStatus(status order.Status) bool {
	validStatuses := []order.Status{
		order.StatusNew,
		order.StatusCancelled,
		order.StatusCompleted,
		order.StatusProcessing,
	}

	return slices.Contains(validStatuses, status)
}

func canTransition(from, to order.Status) bool {
	if from == order.StatusNew {
		return to == order.StatusProcessing || to == order.StatusCancelled
	}
	if from == order.StatusProcessing {
		return to == order.StatusCancelled || to == order.StatusCompleted
	}
	return false
}

func (s *OrderService) UpdateStatus(ctx context.Context, id int64, status order.Status) (order.Order, error) {
	o, err := s.repository.GetByID(ctx, id)
	if err != nil {
		return order.Order{}, err
	}

	if !isValidStatus(status) {
		return order.Order{}, order.ErrInvalidStatus
	}

	if !canTransition(o.Status, status) {
		return order.Order{}, order.ErrInvalidStatusTransition
	}

	change := order.StatusChange{Status: status, ChangedAt: s.eventTime()}
	if err := s.repository.UpdateStatus(ctx, id, o.Status, change); err != nil {
		return order.Order{}, err
	}

	o.Status = status
	o.History = append(o.History, change)
	return o, nil
}

func (s *OrderService) History(ctx context.Context, id int64) ([]order.StatusChange, error) {
	o, err := s.repository.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	return o.History, nil
}
