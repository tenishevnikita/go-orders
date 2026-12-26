package order

import "time"

type Status string

const (
	StatusNew        Status = "new"
	StatusProcessing Status = "processing"
	StatusCompleted  Status = "completed"
	StatusCancelled  Status = "cancelled"
)

type Item struct {
	Name     string `json:"name" validate:"required,min=1" example:"Пицца"`
	Quantity int    `json:"quantity" validate:"required,min=1" example:"1"`
	Price    int64  `json:"price" validate:"required,min=1" example:"500"`
}

type StatusChange struct {
	Status    Status    `json:"status"`
	ChangedAt time.Time `json:"changed_at" example:"2027-01-01T10:00:00Z"`
}

type Order struct {
	ID         int64          `json:"id" example:"1"`
	Items      []Item         `json:"items"`
	TotalPrice int64          `json:"total_price" example:"500"`
	Status     Status         `json:"status"`
	CreatedAt  time.Time      `json:"created_at" example:"2027-01-01T10:00:00Z"`
	History    []StatusChange `json:"-"`
}

type CreateOrderInput struct {
	Items []Item `json:"items" validate:"required,min=1"`
}

type UpdateStatusInput struct {
	Status Status `json:"status" validate:"required" example:"processing"`
}
