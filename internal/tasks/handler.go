package tasks

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"FlexCRM-Backend/internal/customerror"
	"FlexCRM-Backend/internal/middleware"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Handler struct{ pool *pgxpool.Pool }

type Task struct {
	ID           uuid.UUID  `json:"id"`
	CompanyID    uuid.UUID  `json:"company_id"`
	CreatedBy    uuid.UUID  `json:"created_by"`
	AssigneeID   *uuid.UUID `json:"assignee_id"`
	AssigneeName *string    `json:"assignee_name"`
	ClientID     *uuid.UUID `json:"client_id"`
	DealID       *uuid.UUID `json:"deal_id"`
	Title        string     `json:"title"`
	Description  *string    `json:"description"`
	Status       string     `json:"status"`
	Priority     string     `json:"priority"`
	DueAt        *time.Time `json:"due_at"`
	CompletedAt  *time.Time `json:"completed_at"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

func NewHandler(pool *pgxpool.Pool) *Handler { return &Handler{pool: pool} }

func fail(w http.ResponseWriter, status int, code, message string) {
	customerror.SendError(w, &customerror.AppError{HTTPStatus: status, Code: code, Message: message})
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	u, ok := middleware.UserFromContext(r.Context())
	if !ok {
		fail(w, 401, "UNAUTHORIZED", "Требуется авторизация")
		return
	}
	id := uuid.Nil
	if raw := r.PathValue("id"); raw != "" {
		var err error
		id, err = uuid.Parse(raw)
		if err != nil || id == uuid.Nil {
			fail(w, 400, "VALIDATION_ERROR", "Неверный ID задачи")
			return
		}
	}
	var output any
	status := http.StatusOK
	err := pgx.BeginFunc(r.Context(), h.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(r.Context(), `SELECT t.*, NULLIF(trim(concat_ws(' ',u.first_name,u.last_name)),'') AS assignee_name
 FROM tasks t LEFT JOIN users u ON u.id=t.assignee_id AND u.company_id=t.company_id
 WHERE t.company_id=$1 AND ($2 <> 'EMPLOYEE' OR t.assignee_id=$3) AND ($4::uuid IS NULL OR t.id=$4)
 ORDER BY t.created_at,t.id FOR UPDATE OF t`, u.Company_id, u.Role, u.User_id, nullableID(id))
		if err != nil {
			return err
		}
		tasks, err := pgx.CollectRows(rows, pgx.RowToStructByName[Task])
		if err != nil {
			return err
		}
		if id != uuid.Nil && len(tasks) == 0 {
			return &customerror.AppError{HTTPStatus: 404, Code: "TASK_NOT_FOUND", Message: "Задача не найдена"}
		}
		if r.Method == http.MethodGet {
			if id == uuid.Nil {
				output = tasks
			} else {
				output = tasks[0]
			}
			return nil
		}
		if r.Method == http.MethodDelete {
			if u.Role == "EMPLOYEE" {
				return &customerror.AppError{HTTPStatus: 403, Code: "FORBIDDEN", Message: "Недостаточно прав"}
			}
			_, err = tx.Exec(r.Context(), "DELETE FROM tasks WHERE id=$1 AND company_id=$2", id, u.Company_id)
			status = http.StatusNoContent
			return err
		}
		var patch map[string]json.RawMessage
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
		if decoder.Decode(&patch) != nil || patch == nil || decoder.Decode(new(any)) != io.EOF {
			return invalid("Некорректное тело запроса")
		}
		allowed := map[string]bool{"title": true, "description": true, "status": true, "priority": true, "due_at": true, "assignee_id": true, "client_id": true, "deal_id": true}
		for field := range patch {
			if !allowed[field] {
				return invalid("Неизвестное поле")
			}
			if u.Role == "EMPLOYEE" && (r.Method != http.MethodPatch || field != "status") {
				return &customerror.AppError{HTTPStatus: 403, Code: "FORBIDDEN", Message: "Сотрудник может менять только статус своей задачи"}
			}
		}
		if u.Role == "EMPLOYEE" && r.Method == http.MethodPost {
			return &customerror.AppError{HTTPStatus: 403, Code: "FORBIDDEN", Message: "Недостаточно прав"}
		}
		task := Task{ID: uuid.New(), CompanyID: u.Company_id, CreatedBy: u.User_id, Status: "NEW", Priority: "MEDIUM"}
		if id != uuid.Nil {
			task = tasks[0]
		}
		encoded, _ := json.Marshal(task)
		var merged map[string]json.RawMessage
		json.Unmarshal(encoded, &merged)
		for field, value := range patch {
			if (field == "title" || field == "status" || field == "priority") && string(value) == "null" {
				return invalid("Обязательное поле не может быть null")
			}
			merged[field] = value
		}
		encoded, _ = json.Marshal(merged)
		if json.Unmarshal(encoded, &task) != nil {
			return invalid("Неверный формат полей")
		}
		task.Title = strings.TrimSpace(task.Title)
		if task.Title == "" || len(task.Title) > 255 {
			return invalid("Укажите название до 255 байт")
		}
		switch task.Status {
		case "NEW", "IN_PROGRESS", "BLOCKED", "DONE", "CANCELLED":
		default:
			return invalid("Неизвестный статус")
		}
		switch task.Priority {
		case "LOW", "MEDIUM", "HIGH":
		default:
			return invalid("Неизвестный приоритет")
		}
		var valid bool
		err = tx.QueryRow(r.Context(), `SELECT
 ($1::uuid IS NULL OR EXISTS(SELECT 1 FROM users WHERE id=$1 AND company_id=$4 AND is_active)) AND
 ($2::uuid IS NULL OR EXISTS(SELECT 1 FROM clients WHERE id=$2 AND company_id=$4)) AND
 ($3::uuid IS NULL OR EXISTS(SELECT 1 FROM deals WHERE id=$3 AND company_id=$4 AND ($2::uuid IS NULL OR client_id=$2)))`, task.AssigneeID, task.ClientID, task.DealID, u.Company_id).Scan(&valid)
		if err != nil {
			return err
		}
		if !valid {
			return invalid("Исполнитель, клиент или сделка недоступны")
		}
		if task.Status == "DONE" {
			if task.CompletedAt == nil {
				now := time.Now()
				task.CompletedAt = &now
			}
		} else {
			task.CompletedAt = nil
		}
		_, err = tx.Exec(r.Context(), `INSERT INTO tasks(id,company_id,created_by,assignee_id,client_id,deal_id,title,description,status,priority,due_at,completed_at,created_at,updated_at)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,now(),now())
 ON CONFLICT(id) DO UPDATE SET assignee_id=EXCLUDED.assignee_id,client_id=EXCLUDED.client_id,deal_id=EXCLUDED.deal_id,
 title=EXCLUDED.title,description=EXCLUDED.description,status=EXCLUDED.status,priority=EXCLUDED.priority,
 due_at=EXCLUDED.due_at,completed_at=EXCLUDED.completed_at,updated_at=now()`, task.ID, task.CompanyID, task.CreatedBy, task.AssigneeID, task.ClientID, task.DealID, task.Title, task.Description, task.Status, task.Priority, task.DueAt, task.CompletedAt)
		if err != nil {
			return err
		}
		row, err := tx.Query(r.Context(), `SELECT t.*, NULLIF(trim(concat_ws(' ',u.first_name,u.last_name)),'') AS assignee_name FROM tasks t
 LEFT JOIN users u ON u.id=t.assignee_id AND u.company_id=t.company_id WHERE t.id=$1 AND t.company_id=$2`, task.ID, u.Company_id)
		if err != nil {
			return err
		}
		saved, err := pgx.CollectExactlyOneRow(row, pgx.RowToStructByName[Task])
		output = saved
		if r.Method == http.MethodPost {
			status = http.StatusCreated
		}
		return err
	})
	if err != nil {
		var appErr *customerror.AppError
		if errors.As(err, &appErr) {
			customerror.SendError(w, appErr)
		} else {
			log.Printf("tasks: %v", err)
			fail(w, 500, "INTERNAL_ERROR", "Не удалось выполнить операцию с задачей")
		}
		return
	}
	if status == http.StatusNoContent {
		w.WriteHeader(status)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(output)
}

func nullableID(id uuid.UUID) any {
	if id == uuid.Nil {
		return nil
	}
	return id
}
func invalid(message string) error {
	return &customerror.AppError{HTTPStatus: 400, Code: "VALIDATION_ERROR", Message: message}
}
