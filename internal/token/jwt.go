package token

import (
	"fmt"
	"log"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

// Структура с JWT секретом
type TokenManager struct {
	jwtSecret string
}

// Функция создания структуры TokenManager
func NewTokenManager(secret string) *TokenManager {
	return &TokenManager{
		jwtSecret: secret,
	}
}

// Специальные поля для payload JWT
type CustomClaims struct {
	User_id        uuid.UUID `json:"user_id"`
	Role           string    `json:"role"`
	Company_id     uuid.UUID `json:"company_id"`
	SessionVersion int64     `json:"session_version,omitempty"`
	jwt.RegisteredClaims
}

// Функция создания jwt токена
func (manager *TokenManager) CreateToken(user_id, company_id uuid.UUID, role string, expires_at time.Time) (string, error) {
	return manager.CreateSessionToken(user_id, company_id, role, 0, expires_at)
}

func (manager *TokenManager) CreateSessionToken(user_id, company_id uuid.UUID, role string, version int64, expires_at time.Time) (string, error) {
	claims := CustomClaims{
		SessionVersion: version,
		User_id:        user_id,
		Role:           role,
		Company_id:     company_id,
		RegisteredClaims: jwt.RegisteredClaims{
			IssuedAt:  jwt.NewNumericDate(time.Now()),
			ExpiresAt: jwt.NewNumericDate(expires_at),
		},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	signedtoken, err := token.SignedString([]byte(manager.jwtSecret))
	if err != nil {
		log.Printf("%v", err)
		return "", err
	}
	return signedtoken, nil
}

// Функция верификации jwt токена
func (manager *TokenManager) VerifyToken(tokenStr string) (*CustomClaims, error) {
	claims := &CustomClaims{}
	token, err := jwt.NewParser(jwt.WithExpirationRequired(), jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()})).ParseWithClaims(tokenStr, claims, func(token *jwt.Token) (any, error) {
		return []byte(manager.jwtSecret), nil
	})
	if err != nil {
		log.Printf("%v", err)
		return nil, err
	}
	if !token.Valid {
		return nil, fmt.Errorf("invalid token")
	}
	return claims, nil
}
