package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"log"
	"time"

	"FlexCRM-Backend/internal/credentials"
	"FlexCRM-Backend/internal/middleware"

	"golang.org/x/crypto/bcrypt"
)

var (
	errStaleSession     = errors.New("stale session")
	errInvalidReset     = errors.New("invalid password reset token")
	errResetUnavailable = errors.New("password reset unavailable")
)

func (serv *Service) ChangeEmail(ctx context.Context, current middleware.CurrentUser, email, password string) error {
	email, err := credentials.Email(email)
	if err != nil {
		return err
	}
	if err := serv.verifyCurrentPassword(ctx, current, password); err != nil {
		return err
	}
	return serv.repo.UpdateCredentials(ctx, current, &email, nil)
}

func (serv *Service) ChangePassword(ctx context.Context, current middleware.CurrentUser, password, newPassword string) error {
	if err := credentials.Password(newPassword); err != nil {
		return err
	}
	if err := serv.verifyCurrentPassword(ctx, current, password); err != nil {
		return err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(newPassword), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	value := string(hash)
	return serv.repo.UpdateCredentials(ctx, current, nil, &value)
}

func (serv *Service) verifyCurrentPassword(ctx context.Context, current middleware.CurrentUser, password string) error {
	hash, err := serv.repo.CurrentPasswordHash(ctx, current)
	if err != nil {
		return err
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) != nil {
		return ErrDifferentPass
	}
	return nil
}

// StartPasswordReset starts a bounded background queue before the HTTP server is started.
func (serv *Service) StartPasswordReset(ctx context.Context, send func(context.Context, string, string) error) {
	queue := make(chan string, 64)
	serv.resetRequests = queue
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case email := <-queue:
				requestCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
				serv.deliverReset(requestCtx, send, email)
				cancel()
			}
		}
	}()
}

func (serv *Service) RequestPasswordReset(email string) error {
	email, err := credentials.Email(email)
	if err != nil {
		return err
	}
	select {
	case serv.resetRequests <- email:
		return nil
	default:
		return errResetUnavailable
	}
}

func (serv *Service) deliverReset(ctx context.Context, send func(context.Context, string, string) error, email string) {
	token := rand.Text()
	hash := sha256.Sum256([]byte(token))
	issued, err := serv.repo.IssuePasswordReset(ctx, email, hash[:])
	if err != nil {
		log.Print("could not create password reset token")
		return
	}
	if issued {
		if err := send(ctx, email, token); err != nil {
			log.Print("could not deliver password reset email")
		}
	}
}

func (serv *Service) ResetPassword(ctx context.Context, token, password string) error {
	if len(token) < 26 || len(token) > 128 {
		return errInvalidReset
	}
	if err := credentials.Password(password); err != nil {
		return err
	}
	hash := sha256.Sum256([]byte(token))
	valid, err := serv.repo.HasPasswordReset(ctx, hash[:])
	if err != nil {
		return err
	}
	if !valid {
		return errInvalidReset
	}
	passwordHash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	return serv.repo.ApplyPasswordReset(ctx, hash[:], string(passwordHash))
}
