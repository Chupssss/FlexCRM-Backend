package auth

import (
	"FlexCRM-Backend/internal/credentials"
	"FlexCRM-Backend/internal/token"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"log"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
)

// Структура сервиса содержащая структуру с подключением к бд
type Service struct {
	repo          *RepoConn
	tokenManager  *token.TokenManager
	resetRequests chan string
}

// Функция создания структуры сервиса с сохранением подключения к бд
func NewService(repo *RepoConn, tokenManager *token.TokenManager) *Service {
	return &Service{
		repo:         repo,
		tokenManager: tokenManager,
	}
}

// Структура возвращаемая при регистрации в хэндлер
type AuthResult struct {
	AccessToken      string
	RefreshToken     string
	AccessExpiresAt  time.Time
	RefreshExpiresAt time.Time
}

// Функция регистрации Админа и компании
func (serv *Service) Register(ctx context.Context, user *admin_company) (*AuthResult, error) {
	email, err := credentials.Email(user.Email)
	if err != nil {
		return nil, err
	}
	if err := credentials.Password(user.Password); err != nil {
		return nil, err
	}
	if !validRegistrationName(user.First_name) || !validRegistrationName(user.Last_name) || !validRegistrationText(user.Company_name, 255) {
		return nil, ErrInvalidRegistration
	}
	// создание юзера и компании
	password_hash, err := bcrypt.GenerateFromPassword([]byte(user.Password), bcrypt.DefaultCost)
	if err != nil {
		log.Printf("%v", err)
		return nil, err
	}
	role := "ADMIN"
	user_id, company_id, err := serv.repo.CreateUserCompany(ctx, &CreateAdminCompanyParams{
		Company_name: user.Company_name,
		Email:        email,
		PasswordHash: string(password_hash),
		First_name:   user.First_name,
		Last_name:    user.Last_name,
		Role:         role,
	})
	if err != nil {
		return nil, err
	}
	res, err := serv.createTokens(ctx, user_id, company_id, role, 0)
	if err != nil {
		return nil, err
	}
	return res, nil
}

// Функция Логина пользователя
func (serv *Service) Login(ctx context.Context, us *user) (*AuthResult, error) {
	user_data, err := serv.repo.GetUserByEmail(ctx, us.Email)
	if email := strings.TrimSpace(us.Email); errors.Is(err, ErrUserNotFound) && email != us.Email {
		user_data, err = serv.repo.GetUserByEmail(ctx, email)
	}
	if err != nil {
		return nil, err
	}
	// Проверка пароля
	err = bcrypt.CompareHashAndPassword(user_data.Passwordhash, []byte(us.Password))
	if err != nil {
		log.Printf("Password doesn`t compare:%v", err)
		return nil, ErrDifferentPass
	}
	// Проверка активирован ли пользователь
	if !user_data.IsActive {
		return nil, ErrUserDeactive
	}
	res, err := serv.createTokens(ctx, user_data.User_id, user_data.Company_id, user_data.Role, user_data.SessionVersion)
	if err != nil {
		return nil, err
	}
	return res, nil
}

// Функция по созданию refresh и access токенов
func (serv *Service) createTokens(ctx context.Context, userID, companyID uuid.UUID, role string, version int64) (*AuthResult, error) {
	refresh := rand.Text()
	expires := time.Now().AddDate(0, 0, 30)
	result, err := serv.sessionTokens(userID, companyID, role, version, refresh, expires)
	if err != nil {
		return nil, err
	}
	hash := sha256.Sum256([]byte(refresh))
	if err := serv.repo.CreateRefreshToken(ctx, userID, hash[:], expires, version); err != nil {
		return nil, err
	}
	return result, nil
}

func (serv *Service) sessionTokens(userID, companyID uuid.UUID, role string, version int64, refresh string, refreshExpires time.Time) (*AuthResult, error) {
	accessExpires := time.Now().Add(15 * time.Minute)
	access, err := serv.tokenManager.CreateSessionToken(userID, companyID, role, version, accessExpires)
	if err != nil {
		return nil, err
	}
	return &AuthResult{
		AccessToken: access, RefreshToken: refresh,
		AccessExpiresAt: accessExpires, RefreshExpiresAt: refreshExpires,
	}, nil
}

func (serv *Service) RefreshTokens(ctx context.Context, refresh string) (*AuthResult, error) {
	newRefresh := rand.Text()
	expires := time.Now().AddDate(0, 0, 30)
	oldHash := sha256.Sum256([]byte(refresh))
	newHash := sha256.Sum256([]byte(newRefresh))
	account, err := serv.repo.RotateRefreshToken(ctx, oldHash[:], newHash[:], expires)
	if err != nil {
		return nil, err
	}
	return serv.sessionTokens(account.User_id, account.Company_id, account.Role, account.SessionVersion, newRefresh, expires)
}

// Функция LogOut пользователя(удаление refresh-token)
func (serv *Service) LogOut(ctx context.Context, refresh_token string) error {
	hash_refresh_token := sha256.Sum256([]byte(refresh_token)) // хэшируем для бд
	err := serv.repo.DeleteRefreshByRefreshtoken(ctx, hash_refresh_token[:])
	if err != nil {
		return err
	}
	return nil
}

// Функция регистрации работника и менеджера
func (serv *Service) RegisterUser(ctx context.Context, user_data *ManagerOrEmployee, copmany_id uuid.UUID) (uuid.UUID, error) {
	if user_data.Role != "MANAGER" && user_data.Role != "EMPLOYEE" {
		log.Printf("%v", ErrInvalidRole)
		return uuid.Nil, ErrInvalidRole
	}
	email, err := credentials.Email(user_data.Email)
	if err != nil {
		return uuid.Nil, err
	}
	if err := credentials.Password(user_data.Password); err != nil {
		return uuid.Nil, err
	}
	if !validRegistrationName(user_data.First_name) || !validRegistrationName(user_data.Last_name) {
		return uuid.Nil, ErrInvalidRegistration
	}
	password_hash, err := bcrypt.GenerateFromPassword([]byte(user_data.Password), bcrypt.DefaultCost)
	if err != nil {
		log.Printf("%v", err)
		return uuid.Nil, err
	}

	user_id, err := serv.repo.CreateUser(ctx, &UserData{
		Company_id:   copmany_id,
		Email:        email,
		PasswordHash: string(password_hash),
		First_name:   user_data.First_name,
		Last_name:    user_data.Last_name,
		Role:         user_data.Role,
	})
	if err != nil {
		return uuid.Nil, err
	}
	return user_id, nil
}

func validRegistrationName(name string) bool {
	return validRegistrationText(name, 100)
}

func validRegistrationText(text string, limit int) bool {
	return strings.TrimSpace(text) != "" && utf8.RuneCountInString(text) <= limit && !strings.ContainsRune(text, 0)
}
