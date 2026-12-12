package auth

// Ошибки, которые могут вернуться в хэндлер

import (
	"errors"
)

var (
	ErrUserNotFound         = errors.New("user not found")
	ErrDifferentPass        = errors.New("password doesnt coincide")
	ErrUserDeactive         = errors.New("user doenst active")
	ErrRefreshTokenNotFound = errors.New("refresh-token not found")
	ErrInvalidRegistration  = errors.New("invalid registration data")
	ErrInvalidRole          = errors.New("invalid role of user")
)
