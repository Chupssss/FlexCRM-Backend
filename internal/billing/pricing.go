package billing

import (
	"math"
	"math/big"
	"time"

	"github.com/google/uuid"
)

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

func invalidQuote() error {
	return failure(400, "VALIDATION_ERROR", "Проверьте тариф, период и количество пакетов")
}

func (p tariff) price(t target) (int64, error) {
	x := t.Packages
	if x.Users < 0 || x.Clients < 0 || x.Pipelines < 0 ||
		x.Users > math.MaxInt32-p.Users || x.Clients > (math.MaxInt32-p.Clients)/1000 || x.Pipelines > math.MaxInt32-p.Pipelines {
		return 0, invalidQuote()
	}
	total := big.NewInt(p.Monthly)
	for _, item := range [][2]int64{{p.UserFee, x.Users}, {p.ClientFee, x.Clients}, {p.PipelineFee, x.Pipelines}} {
		total.Add(total, new(big.Int).Mul(big.NewInt(item[0]), big.NewInt(item[1])))
	}
	if t.Cycle == "YEARLY" {
		total.Mul(total, big.NewInt(10))
	} else if t.Cycle != "MONTHLY" {
		return 0, invalidQuote()
	}
	if !total.IsInt64() || total.Sign() <= 0 {
		return 0, invalidQuote()
	}
	return total.Int64(), nil
}

type capacity struct{ users, clients, pipelines int64 }

func (p tariff) limits(x packages) capacity {
	return capacity{p.Users + x.Users, p.Clients + 1000*x.Clients, p.Pipelines + x.Pipelines}
}

func (c capacity) covers(old capacity) bool {
	return c.users >= old.users && c.clients >= old.clients && c.pipelines >= old.pipelines
}

func (q *calculatedQuote) recommend(catalog []tariff, need capacity) {
	best := q.Recurring
	for _, p := range catalog {
		candidate := target{PlanID: p.ID, Cycle: q.Target.Cycle, Packages: packages{
			Users: max(0, need.users-p.Users), Clients: max(0, (need.clients-p.Clients+999)/1000), Pipelines: max(0, need.pipelines-p.Pipelines),
		}, Deactivate: q.Target.Deactivate}
		if value, err := p.price(candidate); err == nil && value < best {
			q.Recommended = &candidate
			best = value
			q.Cost = value
		}
	}
}

// Округляем разницу один раз до копейки, без промежуточного float64.
func prorate(amount int64, remaining, period time.Duration) int64 {
	n := new(big.Int).Mul(big.NewInt(amount), big.NewInt(int64(remaining)))
	n.Add(n, big.NewInt(int64(period)/2))
	return n.Quo(n, big.NewInt(int64(period))).Int64()
}

func cycleEnd(start time.Time, cycle string) time.Time {
	start = start.UTC()
	months := 1
	if cycle == "YEARLY" {
		months = 12
	}
	next := start.AddDate(0, months, 1-start.Day())
	days := next.AddDate(0, 1, -1).Day()
	return next.AddDate(0, 0, min(days, start.Day())-1)
}
