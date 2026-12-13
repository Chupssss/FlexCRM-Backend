package auth

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Структура содержащая подключечение к бд
type RepoConn struct {
	conn interface {
		Begin(context.Context) (pgx.Tx, error)
		Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
		QueryRow(context.Context, string, ...any) pgx.Row
	}
}

// Функция сохранения подключения к бд в структуре
func SaveRepoConn(conn *pgxpool.Pool) *RepoConn {
	return &RepoConn{
		conn: conn,
	}
}

func (repo *RepoConn) withTransaction(ctx context.Context, fn func(*RepoConn) error) error {
	return pgx.BeginFunc(ctx, repo.conn, func(tx pgx.Tx) error {
		return fn(&RepoConn{conn: tx})
	})
}

type CreateAdminCompanyParams struct {
	Company_name string
	Email        string
	PasswordHash string
	First_name   string
	Last_name    string
	Role         string
}

// Функция создания пользователя и компании в БД
func (repo *RepoConn) createUserCompany(ctx context.Context, user *CreateAdminCompanyParams) (uuid.UUID, uuid.UUID, error) {
	var company_id uuid.UUID
	err := repo.conn.QueryRow(ctx, "INSERT INTO companies (name, created_at, updated_at) VALUES ($1, $2, $3) RETURNING id", user.Company_name, time.Now(), time.Now()).Scan(&company_id)
	if err != nil {
		log.Printf("%v", err)
		return uuid.Nil, uuid.Nil, err
	}
	var user_id uuid.UUID
	err = repo.conn.QueryRow(ctx, "INSERT INTO users (company_id, email, password_hash, first_name, last_name, role, created_at, updated_at) VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING id", company_id, user.Email, user.PasswordHash, user.First_name, user.Last_name, user.Role, time.Now(), time.Now()).Scan(&user_id)
	if err != nil {
		var pgerr *pgconn.PgError
		log.Printf("%v", err)
		if errors.As(err, &pgerr) {
			if pgerr.Code == "23505" {
				return uuid.Nil, uuid.Nil, ErrEmailAlreadyExists
			}
		}
		return uuid.Nil, uuid.Nil, err
	}
	if _, err = repo.conn.Exec(ctx, "INSERT INTO billing_subscriptions(company_id) VALUES ($1)", company_id); err != nil {
		return uuid.Nil, uuid.Nil, err
	}
	return user_id, company_id, nil
}

// Функция создания refresh-token
func (repo *RepoConn) CreateRefreshToken(ctx context.Context, id uuid.UUID, hash_refresh_token []byte, refresh_expires_time time.Time) error {
	_, err := repo.conn.Exec(ctx, "INSERT INTO refresh_tokens (user_id, token_hash, expires_at, created_at) VALUES ($1, $2, $3, $4)", id, hash_refresh_token, refresh_expires_time, time.Now())
	if err != nil {
		log.Printf("%v", err)
		return err
	}
	return nil
}

// структура с данными пользователя
type User_data struct {
	User_id      uuid.UUID
	Company_id   uuid.UUID
	Role         string
	IsActive     bool
	Passwordhash []byte
}

// Функция получения данных пользователя по его email
func (repo *RepoConn) GetUserByEmail(ctx context.Context, email string) (*User_data, error) {
	var user User_data
	err := repo.conn.QueryRow(ctx, "SELECT id, company_id, role, is_active, password_hash FROM users WHERE email = $1", email).Scan(&user.User_id,
		&user.Company_id,
		&user.Role,
		&user.IsActive,
		&user.Passwordhash,
	)
	if err != nil {
		log.Printf("no row where emails are similar: %v", err)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrUserNotFound
		}
		return nil, err
	}
	return &user, nil
}

// Блокировки удерживаются до завершения ротации сессии.
func (repo *RepoConn) lockRefreshSession(ctx context.Context, tokenHash []byte) (*User_data, time.Time, error) {
	var user User_data
	var expires_at time.Time
	err := repo.conn.QueryRow(ctx, `
		SELECT u.id, u.company_id, u.role, u.is_active, r.expires_at
		FROM users u
		JOIN refresh_tokens r ON r.user_id = u.id
		WHERE r.token_hash = $1
		FOR SHARE OF u FOR UPDATE OF r
	`, tokenHash).Scan(&user.User_id, &user.Company_id, &user.Role, &user.IsActive, &expires_at)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, time.Time{}, ErrRefreshTokenNotFound
		}
		return nil, time.Time{}, err
	}
	return &user, expires_at, nil
}

// Функция удаления Refresh token
func (repo *RepoConn) DeleteRefreshByRefreshtoken(ctx context.Context, hash_refresh_token []byte) error {
	tag, err := repo.conn.Exec(ctx, "DELETE FROM refresh_tokens WHERE token_hash = $1", hash_refresh_token)
	if err != nil {
		log.Printf("error on delete refresh-token: %v", err)
		return err
	}
	if tag.RowsAffected() == 0 {
		log.Printf("no row where token_hash are similar: %v", err)
		return ErrRefreshTokenNotFound
	}
	return nil
}

// Структура с данными о пользователе
type UserData struct {
	Company_id   uuid.UUID
	Email        string
	PasswordHash string
	First_name   string
	Last_name    string
	Role         string
}

// Функция создания пользователя в БД
func (repo *RepoConn) CreateUser(ctx context.Context, user_data *UserData) (uuid.UUID, error) {
	var user_id uuid.UUID
	err := repo.conn.QueryRow(ctx, "INSERT INTO users (company_id, email, password_hash, first_name, last_name, role, created_at, updated_at) VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING id", user_data.Company_id, user_data.Email, user_data.PasswordHash, user_data.First_name, user_data.Last_name, user_data.Role, time.Now(), time.Now()).Scan(&user_id)
	if err != nil {
		var pgerr *pgconn.PgError
		log.Printf("%v", err)
		if errors.As(err, &pgerr) {
			if pgerr.Code == "23505" {
				return uuid.Nil, ErrEmailAlreadyExists
			}
		}
		return uuid.Nil, err
	}
	return user_id, nil
}
