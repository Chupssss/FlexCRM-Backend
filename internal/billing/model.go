package billing

import (
	"time"

	"github.com/google/uuid"
)

type apiError struct {
	Status  int    `json:"-"`
	Code    string `json:"code"`
	Message string `json:"message"`
	Details any    `json:"details,omitempty"`
}

type planCost struct {
	Base     int64 `json:"base"`
	User     int64 `json:"extra_user"`
	Clients  int64 `json:"extra_1000_clients"`
	Pipeline int64 `json:"extra_pipeline"`
}

type planResponse struct {
	ID      uuid.UUID        `json:"id"`
	Code    string           `json:"code"`
	Limits  map[string]int64 `json:"limits"`
	Monthly planCost         `json:"monthly"`
	Yearly  planCost         `json:"yearly"`
}

type periodResponse struct {
	PlanID     uuid.UUID `json:"plan_id"`
	Plan       string    `json:"plan"`
	Cycle      string    `json:"cycle"`
	Packages   packages  `json:"packages"`
	CycleStart time.Time `json:"cycle_start"`
	StartsAt   time.Time `json:"starts_at"`
	EndsAt     time.Time `json:"ends_at"`
}

type resourceUsage struct {
	Base       int64 `json:"base_limit"`
	Additional int64 `json:"additional"`
	Total      int64 `json:"total_limit"`
	Used       int64 `json:"used"`
	Available  int64 `json:"available"`
	Over       int64 `json:"over_limit"`
}

type subscriptionResponse struct {
	TestPayments bool `json:"test_payments"`
	Access       struct {
		Status    string `json:"status"`
		CanManage bool   `json:"can_manage"`
	} `json:"access"`
	TrialUsed   bool                     `json:"trial_used"`
	AutoRenew   bool                     `json:"auto_renew"`
	Current     *periodResponse          `json:"current_or_last,omitempty"`
	Prepaid     *periodResponse          `json:"prepaid,omitempty"`
	Scheduled   any                      `json:"scheduled,omitempty"`
	GraceEndsAt *time.Time               `json:"grace_ends_at,omitempty"`
	DeleteAfter *time.Time               `json:"delete_after,omitempty"`
	Usage       map[string]resourceUsage `json:"usage,omitempty"`
	Recurring   *int64                   `json:"recurring,omitempty"`
}

type paymentResponse struct {
	ID        uuid.UUID  `json:"id"`
	OrderID   uuid.UUID  `json:"order_id"`
	Amount    int64      `json:"amount"`
	State     string     `json:"state"`
	CreatedAt time.Time  `json:"created_at"`
	PaidAt    *time.Time `json:"paid_at,omitempty"`
}

type billingState struct {
	Revision           int64
	Status             string
	Now, Ends, Expires time.Time
	Active             calculation
	Scheduled          *calculation
	Blocked            bool
}

type orderResponse struct {
	ID      uuid.UUID       `json:"id"`
	State   string          `json:"state"`
	Quote   calculatedQuote `json:"quote"`
	Payment *uuid.UUID      `json:"payment_id,omitempty"`
}

type paymentPage struct {
	Items []paymentResponse `json:"items"`
	Next  string            `json:"next_cursor,omitempty"`
}

type Actor struct{ CompanyID, UserID uuid.UUID }

type command struct {
	Resource, Operation string
	RawID               string
	Key, ID             uuid.UUID
	Body                []byte
	Quote               QuoteRequest
	Enabled             *bool
}

type readQuery struct {
	ID     uuid.UUID
	Cursor string
	Limit  string
}

type QuoteRequest struct {
	Kind   string `json:"kind"`
	Target struct {
		PlanID   uuid.UUID `json:"plan_id"`
		Cycle    string    `json:"cycle"`
		Packages struct {
			Users     *int64 `json:"extra_users"`
			Clients   *int64 `json:"client_packs"`
			Pipelines *int64 `json:"extra_pipelines"`
		} `json:"packages"`
		Deactivate []uuid.UUID `json:"deactivate_user_ids"`
	} `json:"target"`
}

type packages struct {
	Users     int64 `json:"extra_users"`
	Clients   int64 `json:"client_packs"`
	Pipelines int64 `json:"extra_pipelines"`
}

type target struct {
	PlanID     uuid.UUID   `json:"plan_id"`
	Cycle      string      `json:"cycle"`
	Packages   packages    `json:"packages"`
	Deactivate []uuid.UUID `json:"deactivate_user_ids,omitempty"`
}

type tariff struct {
	ID          uuid.UUID `json:"id"`
	Code        string    `json:"code"`
	Users       int64     `json:"users_limit"`
	Clients     int64     `json:"clients_limit"`
	Pipelines   int64     `json:"pipelines_limit"`
	Monthly     int64     `json:"monthly"`
	UserFee     int64     `json:"extra_user"`
	ClientFee   int64     `json:"extra_1000_clients"`
	PipelineFee int64     `json:"extra_pipeline"`
}

type calculatedQuote struct {
	ID            uuid.UUID `json:"id"`
	ConfirmBefore time.Time `json:"confirm_before"`
	Effective     time.Time `json:"effective_at"`
	Ends          time.Time `json:"ends_at"`
	Target        target    `json:"target"`
	Due           int64     `json:"due_now"`
	Recurring     int64     `json:"recurring"`
	Credit        int64     `json:"unused_credit"`
	Remainder     int64     `json:"target_remainder"`
	Recommended   *target   `json:"recommended_target,omitempty"`
	Cost          int64     `json:"recommended_cost,omitempty"`
}

type calculation struct {
	Quote      calculatedQuote `json:"quote"`
	Plan       tariff          `json:"plan"`
	Status     string          `json:"status"`
	Scheduled  bool            `json:"scheduled"`
	CycleStart time.Time       `json:"cycle_start"`
}

type capacity struct{ users, clients, pipelines int64 }

type savedCommand struct {
	Operation, Hash string
	Code            int
	Body            []byte
}

type prepaidPeriod struct {
	ID, OrderID uuid.UUID
	Cycle       string
	Calculation calculation
}

type subscriptionSnapshot struct {
	Response                    subscriptionResponse
	Current, Prepaid, Scheduled *uuid.UUID
}
