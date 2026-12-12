package auth

import (
	"FlexCRM-Backend/internal/credentials"
	"FlexCRM-Backend/internal/middleware"
	"context"
	"errors"
	"log"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Структура содержащая подключечение к бд
type RepoConn struct {
	conn *pgxpool.Pool
}

// Функция сохранения подключения к бд в структуре
func SaveRepoConn(conn *pgxpool.Pool) *RepoConn {
	return &RepoConn{
		conn: conn,
	}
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
func (repo *RepoConn) CreateUserCompany(ctx context.Context, user *CreateAdminCompanyParams) (uuid.UUID, uuid.UUID, error) {
	tx, err := repo.conn.Begin(ctx) // начало транзакции
	if err != nil {
		log.Printf("%v", err)
		return uuid.Nil, uuid.Nil, err
	}
	defer tx.Rollback(ctx)
	var company_id uuid.UUID
	err = tx.QueryRow(ctx, "INSERT INTO companies (name, created_at, updated_at) VALUES ($1, $2, $3) RETURNING id", user.Company_name, time.Now(), time.Now()).Scan(&company_id)
	if err != nil {
		log.Printf("%v", err)
		return uuid.Nil, uuid.Nil, err
	}
	var user_id uuid.UUID
	err = tx.QueryRow(ctx, "INSERT INTO users (company_id, email, password_hash, first_name, last_name, role, created_at, updated_at) VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING id", company_id, user.Email, user.PasswordHash, user.First_name, user.Last_name, user.Role, time.Now(), time.Now()).Scan(&user_id)
	if err != nil {
		return uuid.Nil, uuid.Nil, credentials.MapEmailConflict(err)
	}
	err = tx.Commit(ctx) // заканчиваем транзакцию
	if err != nil {
		log.Printf("%v", err)
		return uuid.Nil, uuid.Nil, err
	}
	return user_id, company_id, nil
}

// Функция создания refresh-token
func (repo *RepoConn) CreateRefreshToken(ctx context.Context, id uuid.UUID, hash []byte, expires time.Time, version int64) error {
	_, err := repo.conn.Exec(ctx, "INSERT INTO refresh_tokens (user_id, token_hash, expires_at, session_version) VALUES ($1, $2, $3, $4)", id, hash, expires, version)
	return err
}

// структура с данными пользователя
type User_data struct {
	User_id        uuid.UUID
	Company_id     uuid.UUID
	Role           string
	IsActive       bool
	Passwordhash   []byte
	SessionVersion int64
}

// Функция получения данных пользователя по его email
func (repo *RepoConn) GetUserByEmail(ctx context.Context, email string) (*User_data, error) {
	var user User_data
	err := repo.conn.QueryRow(ctx, "SELECT id, company_id, role, is_active, password_hash, session_version FROM users WHERE email = $1", email).Scan(&user.User_id,
		&user.Company_id,
		&user.Role,
		&user.IsActive,
		&user.Passwordhash,
		&user.SessionVersion,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrUserNotFound
		}
		return nil, err
	}
	return &user, nil
}

func (repo *RepoConn) LookupAccount(ctx context.Context, userID, companyID uuid.UUID) (middleware.AccountState, error) {
	var account middleware.AccountState
	err := repo.conn.QueryRow(ctx, `SELECT role, is_active, session_version FROM users
  WHERE id = $1 AND company_id = $2`, userID, companyID).Scan(&account.Role, &account.Active, &account.SessionVersion)
	if errors.Is(err, pgx.ErrNoRows) {
		return account, nil
	}
	return account, err
}

func (repo *RepoConn) RotateRefreshToken(ctx context.Context, oldHash, newHash []byte, expires time.Time) (User_data, error) {
	var user User_data
	err := repo.conn.QueryRow(ctx, `
  UPDATE refresh_tokens AS token
  SET token_hash = $2, expires_at = $3, created_at = NOW()
  FROM users AS account
  WHERE token.token_hash = $1 AND token.expires_at > NOW() AND token.user_id = account.id
    AND account.is_active AND token.session_version = account.session_version
  RETURNING account.id, account.company_id, account.role, token.session_version
 `, oldHash, newHash, expires).Scan(&user.User_id, &user.Company_id, &user.Role, &user.SessionVersion)
	if errors.Is(err, pgx.ErrNoRows) {
		return user, ErrRefreshTokenNotFound
	}
	return user, err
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
		return uuid.Nil, credentials.MapEmailConflict(err)
	}
	return user_id, nil
}
