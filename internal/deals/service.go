package deals

import (
	"context"
	"errors"
	"math"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
)

var (
	errInvalidDealData = errors.New("invalid deal data")
	errDealNotFound    = errors.New("deal not found")
	errRelatedNotFound = errors.New("related deal entity not found")
	errLinkedTasks     = errors.New("deal has linked tasks")
)

type Repository interface {
	GetBoard(ctx context.Context, companyID uuid.UUID) (*BoardResponse, error)
	Update(ctx context.Context, companyID, id uuid.UUID, input UpdateRequest) (*MutationResponse, error)
	MoveStage(ctx context.Context, companyID, id, stageID uuid.UUID) (*MutationResponse, error)
	Delete(ctx context.Context, companyID, id uuid.UUID) error
	Create(ctx context.Context, companyID, createdBy uuid.UUID, input CreateDealRequest) (*CreateDealResponse, error)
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

func (s *Service) Update(ctx context.Context, companyID, id uuid.UUID, input UpdateRequest) (*MutationResponse, error) {
	if !input.Title.Set && !input.Description.Set && !input.Amount.Set && !input.Currency.Set &&
		!input.ExpectedCloseAt.Set && !input.ClientID.Set && !input.ResponsibleUserID.Set {
		return nil, errInvalidDealData
	}
	if input.Title.Set {
		if input.Title.Value == nil {
			return nil, errInvalidDealData
		}
		title := strings.TrimSpace(*input.Title.Value)
		if title == "" || utf8.RuneCountInString(title) > 255 || strings.ContainsRune(title, 0) {
			return nil, errInvalidDealData
		}
		input.Title.Value = &title
	}
	if input.Description.Value != nil && strings.ContainsRune(*input.Description.Value, 0) {
		return nil, errInvalidDealData
	}
	if input.Amount.Value != nil {
		amount := *input.Amount.Value
		if amount < 0 || amount > 9999999999999.99 || math.Round(amount*100)/100 != amount {
			return nil, errInvalidDealData
		}
	}
	if input.Currency.Set && (input.Currency.Value == nil || !validCurrency(*input.Currency.Value)) {
		return nil, errInvalidDealData
	}
	if input.ClientID.Set && (input.ClientID.Value == nil || *input.ClientID.Value == uuid.Nil) {
		return nil, errInvalidDealData
	}
	if input.ResponsibleUserID.Value != nil && *input.ResponsibleUserID.Value == uuid.Nil {
		return nil, errInvalidDealData
	}
	return s.repository.Update(ctx, companyID, id, input)
}

func validCurrency(currency string) bool {
	if len(currency) != 3 {
		return false
	}
	for i := range currency {
		if currency[i] < 'A' || currency[i] > 'Z' {
			return false
		}
	}
	return true
}

func (s *Service) MoveStage(ctx context.Context, companyID, id, stageID uuid.UUID) (*MutationResponse, error) {
	if stageID == uuid.Nil {
		return nil, errInvalidDealData
	}
	return s.repository.MoveStage(ctx, companyID, id, stageID)
}

func (s *Service) Delete(ctx context.Context, companyID, id uuid.UUID) error {
	return s.repository.Delete(ctx, companyID, id)
}

func (s *Service) Create(
	ctx context.Context,
	companyID, createdBy uuid.UUID,
	input CreateDealRequest,
) (*CreateDealResponse, error) {
	input.Title = strings.TrimSpace(input.Title)
	input.Currency = strings.TrimSpace(input.Currency)

	if input.Title == "" || utf8.RuneCountInString(input.Title) > 255 ||
		strings.ContainsRune(input.Title, 0) ||
		input.PipelineID == uuid.Nil || input.StageID == uuid.Nil ||
		input.ClientID == uuid.Nil || input.ResponsibleUserID == uuid.Nil ||
		input.Amount == nil || !validCurrency(input.Currency) {
		return nil, errInvalidDealData
	}
	if input.Description != nil && strings.ContainsRune(*input.Description, 0) {
		return nil, errInvalidDealData
	}
	amount := *input.Amount
	if amount < 0 || amount > 9999999999999.99 || math.Round(amount*100)/100 != amount {
		return nil, errInvalidDealData
	}

	return s.repository.Create(ctx, companyID, createdBy, input)
}
