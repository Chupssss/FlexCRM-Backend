package deals

import (
	"context"

	"github.com/google/uuid"
)

type Repository interface {
	GetBoard(ctx context.Context, companyID uuid.UUID) (*BoardResponse, error)
}

type Service struct {
	repository Repository
}

func NewService(repository Repository) *Service {
	return &Service{repository: repository}
}

func (s *Service) GetBoard(ctx context.Context, companyID uuid.UUID) (*BoardResponse, error) {
	return s.repository.GetBoard(ctx, companyID)
}
