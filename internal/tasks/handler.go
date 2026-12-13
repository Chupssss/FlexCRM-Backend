package tasks

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"FlexCRM-Backend/internal/customerror"
	"FlexCRM-Backend/internal/middleware"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Handler struct{ pool *pgxpool.Pool }

func NewHandler(pool *pgxpool.Pool) *Handler { return &Handler{pool: pool} }

type Task struct {
	CompanyID    uuid.UUID  `json:"company_id"`
	CreatedBy    uuid.UUID  `json:"created_by"`
	ID           uuid.UUID  `json:"id"`
	Title        string     `json:"title"`
	Description  *string    `json:"description"`
	AssigneeID   *uuid.UUID `json:"assignee_id"`
	AssigneeName *string    `json:"assignee_name"`
	ClientID     *uuid.UUID `json:"client_id"`
	DealID       *uuid.UUID `json:"deal_id"`
	Status       string     `json:"status"`
	Priority     string     `json:"priority"`
	DueAt        *time.Time `json:"due_at"`
	CompletedAt  *time.Time `json:"completed_at"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
}
type field[T any] struct {
	Set   bool
	Value *T
}

func (f *field[T]) UnmarshalJSON(b []byte) error { f.Set = true; return json.Unmarshal(b, &f.Value) }

type input struct {
	Title       field[string]    `json:"title"`
	Description field[string]    `json:"description"`
	AssigneeID  field[uuid.UUID] `json:"assignee_id"`
	ClientID    field[uuid.UUID] `json:"client_id"`
	DealID      field[uuid.UUID] `json:"deal_id"`
	Status      field[string]    `json:"status"`
	Priority    field[string]    `json:"priority"`
	DueAt       field[time.Time] `json:"due_at"`
}

var notFound = errors.New("task not found")
var invalid = errors.New("invalid task")
var forbidden = errors.New("forbidden task operation")

const columns = `t.id,t.company_id,t.created_by,t.title,t.description,t.assignee_id,
 (SELECT NULLIF(trim(concat_ws(' ',u.first_name,u.last_name)),'') FROM users u WHERE u.id=t.assignee_id AND u.company_id=t.company_id),
 t.client_id,t.deal_id,t.status,t.priority,t.due_at,t.completed_at,t.created_at,t.updated_at`

func scan(row pgx.Row) (Task, error) {
	var t Task
	err := row.Scan(&t.ID, &t.CompanyID, &t.CreatedBy, &t.Title, &t.Description, &t.AssigneeID, &t.AssigneeName, &t.ClientID, &t.DealID, &t.Status, &t.Priority, &t.DueAt, &t.CompletedAt, &t.CreatedAt, &t.UpdatedAt)
	return t, err
}
func fail(w http.ResponseWriter, err error) {
	p := customerror.AppError{HTTPStatus: 500, Code: "INTERNAL_ERROR", Message: "Не удалось выполнить действие с задачей"}
	switch {
	case errors.Is(err, invalid):
		p = customerror.AppError{HTTPStatus: 400, Code: "VALIDATION_ERROR", Message: "Проверьте параметры задачи"}
	case errors.Is(err, notFound), errors.Is(err, pgx.ErrNoRows):
		p = customerror.AppError{HTTPStatus: 404, Code: "TASK_NOT_FOUND", Message: "Задача не найдена"}
	case errors.Is(err, forbidden):
		p = customerror.AppError{HTTPStatus: 403, Code: "FORBIDDEN", Message: "Недостаточно прав для изменения задачи"}
	default:
		log.Printf("tasks: %v", err)
	}
	customerror.SendError(w, &p)
}
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	u, ok := middleware.UserFromContext(r.Context())
	if !ok {
		customerror.SendError(w, &customerror.AppError{HTTPStatus: 401, Code: "UNAUTHORIZED", Message: "Требуется авторизация"})
		return
	}
	manager := u.Role == "ADMIN" || u.Role == "MANAGER"
	if !manager && u.Role != "EMPLOYEE" {
		fail(w, forbidden)
		return
	}
	if r.Method == http.MethodGet {
		if raw := r.PathValue("id"); raw != "" {
			id, err := uuid.Parse(raw)
			if err != nil || id == uuid.Nil {
				fail(w, invalid)
				return
			}
			t, err := scan(h.pool.QueryRow(r.Context(), "SELECT "+columns+" FROM tasks t WHERE t.company_id=$1 AND t.id=$2 AND ($3 OR t.assignee_id=$4)", u.Company_id, id, manager, u.User_id))
			if err != nil {
				fail(w, err)
				return
			}
			respond(w, 200, t)
			return
		}
		rows, err := h.pool.Query(r.Context(), "SELECT "+columns+" FROM tasks t WHERE t.company_id=$1 AND ($2 OR t.assignee_id=$3) ORDER BY t.due_at NULLS LAST,t.created_at,t.id", u.Company_id, manager, u.User_id)
		if err != nil {
			fail(w, err)
			return
		}
		defer rows.Close()
		list := make([]Task, 0)
		for rows.Next() {
			t, err := scan(rows)
			if err != nil {
				fail(w, err)
				return
			}
			list = append(list, t)
		}
		if err := rows.Err(); err != nil {
			fail(w, err)
			return
		}
		respond(w, 200, list)
		return
	}
	if r.Method == http.MethodPost && !manager {
		fail(w, forbidden)
		return
	}
	if r.Method == http.MethodDelete && !manager {
		fail(w, forbidden)
		return
	}
	var in input
	if r.Method != http.MethodDelete {
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536))
		d.DisallowUnknownFields()
		if d.Decode(&in) != nil || d.Decode(new(any)) != io.EOF {
			fail(w, invalid)
			return
		}
	}
	var result Task
	err := pgx.BeginFunc(r.Context(), h.pool, func(tx pgx.Tx) error {
		var t Task
		if r.Method == http.MethodPost {
			t = Task{ID: uuid.New(), Status: "NEW", Priority: "MEDIUM"}
			if !in.Title.Set {
				return invalid
			}
		} else {
			id, err := uuid.Parse(r.PathValue("id"))
			if err != nil || id == uuid.Nil {
				return invalid
			}
			var locked uuid.UUID
			err = tx.QueryRow(r.Context(), `SELECT id FROM tasks WHERE company_id=$1 AND id=$2 AND ($3 OR assignee_id=$4) FOR UPDATE`, u.Company_id, id, manager, u.User_id).Scan(&locked)
			if err != nil {
				return err
			}
			t, err = scan(tx.QueryRow(r.Context(), "SELECT "+columns+" FROM tasks t WHERE t.id=$1 AND t.company_id=$2", id, u.Company_id))
			if err != nil {
				return err
			}
		}
		if r.Method == http.MethodDelete {
			if _, err := tx.Exec(r.Context(), "DELETE FROM comments WHERE task_id=$1 AND company_id=$2", t.ID, u.Company_id); err != nil {
				return err
			}
			_, err := tx.Exec(r.Context(), "DELETE FROM tasks WHERE id=$1 AND company_id=$2", t.ID, u.Company_id)
			return err
		}
		if !manager && (in.Title.Set || in.Description.Set || in.AssigneeID.Set || in.ClientID.Set || in.DealID.Set || in.Priority.Set || in.DueAt.Set) {
			return forbidden
		}
		if !in.Title.Set && !in.Description.Set && !in.AssigneeID.Set && !in.ClientID.Set && !in.DealID.Set && !in.Status.Set && !in.Priority.Set && !in.DueAt.Set {
			return invalid
		}
		if in.Title.Set {
			if in.Title.Value == nil {
				return invalid
			}
			t.Title = strings.TrimSpace(*in.Title.Value)
		}
		if t.Title == "" || utf8.RuneCountInString(t.Title) > 255 || strings.ContainsRune(t.Title, 0) {
			return invalid
		}
		if in.Description.Set {
			t.Description = in.Description.Value
		}
		if t.Description != nil && (utf8.RuneCountInString(*t.Description) > 10000 || strings.ContainsRune(*t.Description, 0)) {
			return invalid
		}
		if in.Status.Set {
			if in.Status.Value == nil {
				return invalid
			}
			t.Status = *in.Status.Value
		}
		switch t.Status {
		case "NEW", "IN_PROGRESS", "BLOCKED", "DONE", "CANCELLED":
		default:
			return invalid
		}
		if in.Priority.Set {
			if in.Priority.Value == nil {
				return invalid
			}
			t.Priority = *in.Priority.Value
		}
		switch t.Priority {
		case "LOW", "MEDIUM", "HIGH":
		default:
			return invalid
		}
		oldAssignee := t.AssigneeID
		if in.AssigneeID.Set {
			t.AssigneeID = in.AssigneeID.Value
		}
		if in.ClientID.Set {
			t.ClientID = in.ClientID.Value
		}
		if in.DealID.Set {
			t.DealID = in.DealID.Value
		}
		if in.DueAt.Set {
			t.DueAt = in.DueAt.Value
		}
		for _, ref := range []struct {
			id      *uuid.UUID
			changed bool
			table   string
		}{{t.AssigneeID, in.AssigneeID.Set, "users"}, {t.ClientID, in.ClientID.Set, "clients"}, {t.DealID, in.DealID.Set, "deals"}} {
			if ref.id == nil {
				continue
			}
			if *ref.id == uuid.Nil {
				return invalid
			}
			if !ref.changed && r.Method != http.MethodPost {
				continue
			}
			query := "SELECT id FROM " + ref.table + " WHERE id=$1 AND company_id=$2"
			if ref.table == "users" {
				query += " AND (is_active OR $3::boolean)"
			}
			query += " FOR SHARE"
			var id uuid.UUID
			args := []any{*ref.id, u.Company_id}
			if ref.table == "users" {
				args = append(args, oldAssignee != nil && *oldAssignee == *ref.id)
			}
			if err := tx.QueryRow(r.Context(), query, args...).Scan(&id); err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return invalid
				}
				return err
			}
		}
		if t.DealID != nil && t.ClientID != nil {
			var same bool
			if err := tx.QueryRow(r.Context(), "SELECT client_id=$2 FROM deals WHERE id=$1 AND company_id=$3", t.DealID, t.ClientID, u.Company_id).Scan(&same); err != nil {
				return err
			}
			if !same {
				return invalid
			}
		}
		if r.Method == http.MethodPost {
			_, err := tx.Exec(r.Context(), `INSERT INTO tasks(id,company_id,created_by,title,description,assignee_id,client_id,deal_id,status,priority,due_at,completed_at,created_at,updated_at)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,CASE WHEN $9::varchar IN ('DONE','CANCELLED') THEN now() END,now(),now())`, t.ID, u.Company_id, u.User_id, t.Title, t.Description, t.AssigneeID, t.ClientID, t.DealID, t.Status, t.Priority, t.DueAt)
			if err != nil {
				return err
			}
		} else {
			_, err := tx.Exec(r.Context(), `UPDATE tasks SET title=$3,description=$4,assignee_id=$5,client_id=$6,deal_id=$7,status=$8,priority=$9,due_at=$10,
 completed_at=CASE WHEN $8::varchar IN ('DONE','CANCELLED') THEN COALESCE(completed_at,now()) ELSE NULL END,updated_at=now() WHERE id=$1 AND company_id=$2`, t.ID, u.Company_id, t.Title, t.Description, t.AssigneeID, t.ClientID, t.DealID, t.Status, t.Priority, t.DueAt)
			if err != nil {
				return err
			}
		}
		var err error
		result, err = scan(tx.QueryRow(r.Context(), "SELECT "+columns+" FROM tasks t WHERE t.id=$1 AND t.company_id=$2", t.ID, u.Company_id))
		return err
	})
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23503" {
		err = invalid
	}
	if err != nil {
		fail(w, err)
		return
	}
	if r.Method == http.MethodDelete {
		w.WriteHeader(204)
		return
	}
	status := 200
	if r.Method == http.MethodPost {
		status = 201
	}
	respond(w, status, result)
}
func respond(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(data); err != nil {
		log.Printf("tasks response: %v", err)
	}
}
