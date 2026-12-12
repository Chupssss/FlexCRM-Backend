package users

import (
	"FlexCRM-Backend/internal/credentials"
	"context"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
)

type Service struct {
	repo *Repository
}

func NewService(repo *Repository) *Service {
	return &Service{
		repo: repo,
	}
}

func (s *Service) Create(
	ctx context.Context,
	companyID uuid.UUID,
	req CreateUserRequest,
) (*User, error) {

	firstName := strings.TrimSpace(req.FirstName)
	if companyID == uuid.Nil || firstName == "" || strings.ContainsRune(firstName, 0) || utf8.RuneCountInString(firstName) > 100 ||
		(utf8.RuneCountInString(req.LastName) > 100 || strings.ContainsRune(req.LastName, 0)) || (req.Role != "MANAGER" && req.Role != "EMPLOYEE") {
		return nil, ErrInvalidUserData
	}
	email, err := credentials.Email(req.Email)
	if err != nil {
		return nil, err
	}
	if err := credentials.Password(req.Password); err != nil {
		return nil, err
	}

	// Хеширование пароля
	passwordHash, err := bcrypt.GenerateFromPassword(
		[]byte(req.Password),
		bcrypt.DefaultCost,
	)
	if err != nil {
		return nil, err
	}

	now := time.Now()

	// Формирование пользователя
	user := User{
		ID:            uuid.New(),
		CompanyID:     companyID,
		Email:         email,
		Password_Hash: string(passwordHash),
		First_Name:    firstName,
		Last_Name:     &req.LastName,
		Role:          req.Role,
		Is_active:     true,
		Created_at:    now,
		Updated_at:    now,
	}

	return s.repo.Create(ctx, user)
}

func (s *Service) Update(
	ctx context.Context,
	userID uuid.UUID,
	companyID uuid.UUID,
	req UpdateUserRequest,
) (*User, error) {

	if req.FirstName == nil && req.LastName == nil && req.Role == nil && req.IsActive == nil {
		return nil, ErrInvalidUserData
	}
	if req.FirstName != nil {
		firstName := strings.TrimSpace(*req.FirstName)
		if firstName == "" || strings.ContainsRune(firstName, 0) || utf8.RuneCountInString(firstName) > 100 {
			return nil, ErrInvalidUserData
		}
		req.FirstName = &firstName
	}
	if req.LastName != nil && (utf8.RuneCountInString(*req.LastName) > 100 || strings.ContainsRune(*req.LastName, 0)) {
		return nil, ErrInvalidUserData
	}

	if req.Role != nil {
		switch *req.Role {
		case "MANAGER", "EMPLOYEE":
		default:
			return nil, ErrInvalidUserData
		}
	}

	// Получаем пользователя только из текущей компании
	existingUser, err := s.repo.GetById(ctx, userID, companyID)
	if err != nil {
		return nil, err
	}

	// Запрещаем понижать или деактивировать ADMIN
	if existingUser.Role == "ADMIN" {
		if req.Role != nil && *req.Role != "ADMIN" {
			return nil, ErrAdminProtected
		}

		if req.IsActive != nil && !*req.IsActive {
			return nil, ErrAdminProtected
		}
	}

	return s.repo.Update(ctx, userID, companyID, req)
}

func (s *Service) GetAll(
	ctx context.Context,
	companyID uuid.UUID,
) ([]User, error) {

	if companyID == uuid.Nil {
		return nil, ErrInvalidUserData
	}

	return s.repo.GetAll(ctx, companyID)
}
func (s *Service) GetById(
	ctx context.Context,
	userID uuid.UUID,
	companyID uuid.UUID,
) (*User, error) {

	if userID == uuid.Nil || companyID == uuid.Nil {
		return nil, ErrInvalidUserData
	}

	return s.repo.GetById(ctx, userID, companyID)
}
