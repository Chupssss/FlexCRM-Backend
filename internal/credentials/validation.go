package credentials

import (
	"errors"
	"net/mail"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgconn"
)

var (
	ErrEmail      = errors.New("Укажите корректный email")
	ErrPassword   = errors.New("Пароль должен содержать не менее 8 символов, не более 72 байт UTF-8, строчную и заглавную буквы и цифру")
	ErrEmailInUse = errors.New("Email уже используется")
)

func Email(input string) (string, error) {
	email := strings.TrimSpace(input)
	address, err := mail.ParseAddress(email)
	if err != nil || address.Address != email || !strings.Contains(email, "@") || len(email) > 254 {
		return "", ErrEmail
	}
	return email, nil
}

func Password(password string) error {
	if len(password) > 72 || utf8.RuneCountInString(password) < 8 {
		return ErrPassword
	}
	var upper, lower, digit bool
	for _, char := range password {
		upper = upper || unicode.IsUpper(char)
		lower = lower || unicode.IsLower(char)
		digit = digit || unicode.IsDigit(char)
	}
	if !upper || !lower || !digit {
		return ErrPassword
	}
	return nil
}

func MapEmailConflict(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "users_email_key" {
		return ErrEmailInUse
	}
	return err
}
