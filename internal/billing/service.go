package billing

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math"
	"math/big"
	"net"
	"os"
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"
)

// Service implements access rules, pricing and subscription transitions.
// The repository is scoped to a transaction for every mutation.

type Service struct{ repo *Repository }

func NewService(repo *Repository) *Service { return &Service{repo: repo} }

func (s *Service) authorize(ctx context.Context, actor Actor, resource string) (role, status string, err error) {
	if resource == "test/finish-trial" && !testPayments(ctx) {
		return "", "", failure(404, "NOT_FOUND", "Метод недоступен")
	}
	if err = s.repo.deactivateDue(ctx, actor.CompanyID); err != nil {
		return
	}
	role, status, err = s.repo.actorAccess(ctx, actor.CompanyID, actor.UserID)
	if isMissing(err) {
		err = failure(401, "UNAUTHORIZED", "Требуется авторизация")
		return
	}
	if err == nil && resource != "access" && role != "ADMIN" {
		err = failure(403, "SUBSCRIPTION_ADMIN_REQUIRED", "Обратитесь к администратору компании")
	}
	return
}

func (s *Service) read(ctx context.Context, company uuid.UUID, resource, role, status string, q readQuery) (any, error) {
	switch resource {
	case "access":
		return map[string]any{"status": status, "can_manage": role == "ADMIN"}, nil
	case "plans":
		return s.repo.plans(ctx)
	case "subscription":
		return s.subscription(ctx, company)
	case "payments":
		if status == "EXPIRED" {
			return nil, expired()
		}
		limit := 20
		if q.Limit != "" {
			var err error
			limit, err = strconv.Atoi(q.Limit)
			if err != nil || limit < 1 || limit > 100 {
				return nil, invalidRequest
			}
		}
		return s.payments(ctx, company, q.Cursor, limit)
	case "orders/{id}":
		return s.order(ctx, company, q.ID)
	}
	return nil, invalidRequest
}

// The result and the state change are committed together under the subscription lock.
func (s *Service) mutate(ctx context.Context, company uuid.UUID, cmd command) (int, []byte, error) {
	var code int
	var data []byte
	err := s.repo.transaction(ctx, func(repo *Repository) error {
		if err := repo.lockSubscription(ctx, company); err != nil {
			return err
		}
		hash := fmt.Sprintf("%x", sha256.Sum256(cmd.Body))
		prev, err := repo.savedCommand(ctx, company, cmd.Key)
		if err == nil {
			if prev.Operation != cmd.Operation || prev.Hash != hash {
				return failure(409, "IDEMPOTENCY_CONFLICT", "Ключ уже использован для другого запроса")
			}
			code, data = prev.Code, prev.Body
			return nil
		}
		if !isMissing(err) {
			return err
		}
		result, err := NewService(repo).execute(ctx, company, cmd)
		if err != nil {
			return err
		}
		data, err = json.Marshal(result)
		if err != nil {
			return err
		}
		code = 200
		if cmd.Resource == "quotes" {
			code = 201
		}
		return repo.saveCommand(ctx, company, cmd.Key, savedCommand{cmd.Operation, hash, code, data})
	})
	return code, data, err
}

func (s *Service) execute(ctx context.Context, company uuid.UUID, cmd command) (any, error) {
	status, err := s.repo.accessStatus(ctx, company)
	if err != nil {
		return nil, err
	}
	if cmd.Resource == "orders/{id}" && status == "EXPIRED" {
		return nil, expired()
	}
	if err = decodeCommand(&cmd); err != nil {
		return nil, err
	}
	switch cmd.Resource {
	case "test/finish-trial":
		return s.finishTrialForTest(ctx, company)
	case "trial":
		if status != "NO_SUBSCRIPTION" {
			return nil, failure(409, "TRIAL_ALREADY_USED", "Пробный период недоступен")
		}
		if err = s.repo.insertTrial(ctx, company); err != nil {
			return nil, err
		}
		if err = s.repo.incrementRevision(ctx, company); err != nil {
			return nil, err
		}
		return s.subscription(ctx, company)
	case "quotes":
		return s.quote(ctx, company, cmd.Quote)
	case "orders":
		return s.confirm(ctx, company, cmd.ID)
	case "orders/{id}":
		return s.cancelOrder(ctx, company, cmd.ID)
	case "auto-renew":
		if status == "EXPIRED" {
			return nil, expired()
		}
		updated, err := s.repo.setAutoRenew(ctx, company, *cmd.Enabled)
		if err != nil {
			return nil, err
		}
		if !updated {
			return nil, failure(409, "PAYMENT_METHOD_REQUIRED", "Требуется оплаченная подписка и способ оплаты")
		}
		return struct {
			Enabled *bool `json:"auto_renew"`
		}{cmd.Enabled}, nil
	}
	return nil, invalidRequest
}

// Вызывается после блокировки подписки в транзакции команды.
func (svc *Service) confirm(ctx context.Context, company, id uuid.UUID) (any, error) {
	s, err := svc.repo.currentBilling(ctx, company)
	if err != nil {
		return nil, err
	}
	c, revision, state, plan, err := svc.repo.lockQuote(ctx, company, id)
	if isMissing(err) {
		return nil, missingOrder()
	}
	if err != nil {
		return nil, err
	}
	q := c.Quote
	if state != "QUOTED" || revision != s.Revision || c.Status != s.Status || !s.Now.Before(q.ConfirmBefore) || c.Plan != plan {
		return nil, staleQuote()
	}
	if s.Blocked {
		return nil, pendingChange()
	}
	if err = svc.checkSeats(ctx, company, q.Target, plan.Users+q.Target.Packages.Users); err != nil {
		return nil, err
	}
	if c.Scheduled {
		if s.Scheduled != nil {
			return nil, pendingChange()
		}
		err = svc.repo.setOrderState(ctx, id, "SCHEDULED")
	} else {
		if q.Due > 0 {
			if !testPayments(ctx) {
				return nil, failure(402, "PAYMENT_FAILED", "Оплата не подключена")
			}
			if err = svc.repo.recordTestPayment(ctx, company, q, uuid.New()); err != nil {
				return nil, err
			}
		}
		err = svc.activate(ctx, company, s, c)
	}
	if err != nil {
		return nil, err
	}
	return svc.finishOrder(ctx, company, id)
}

func (svc *Service) activate(ctx context.Context, company uuid.UUID, s billingState, c calculation) error {
	q := c.Quote
	t := q.Target

	switch s.Status {
	case "NO_SUBSCRIPTION", "EXPIRED":
		q.Effective, c.CycleStart = s.Now, s.Now
		q.Ends = cycleEnd(s.Now, t.Cycle)
	case "ACTIVE":
		q.Effective = s.Now
		count, err := svc.repo.endPaidPeriod(ctx, company)
		if err != nil {
			return err
		}
		if count != 1 {
			return staleQuote()
		}
	}
	if s.Scheduled != nil {
		scheduled := s.Scheduled.Quote.Target
		state := "CANCELED"
		if t.PlanID == scheduled.PlanID && t.Cycle == scheduled.Cycle && t.Packages == scheduled.Packages {
			state = "APPLIED"
		}
		if err := svc.repo.setOrderState(ctx, s.Scheduled.Quote.ID, state); err != nil {
			return err
		}
	}
	c.Quote = q
	if err := svc.repo.applyOrder(ctx, c); err != nil {
		return err
	}
	if err := svc.repo.insertPaidPeriod(ctx, company, c); err != nil {
		return err
	}
	return svc.repo.deactivateDue(ctx, company)
}

// Автопродление использует тот же расчёт и те же проверки, что и ручная оплата.
func (svc *Service) renew(ctx context.Context, company uuid.UUID) error {
	s, err := svc.repo.currentBilling(ctx, company)
	if err != nil {
		return err
	}
	if s.Status != "GRACE_PERIOD" {
		return nil
	}
	t := s.Active.Quote.Target
	t.Deactivate = nil
	if s.Scheduled != nil {
		t = s.Scheduled.Quote.Target

		count, active, err := svc.repo.activeSeats(ctx, company, t.Deactivate)
		if err != nil {
			return err
		}
		excess := max(0, count-s.Scheduled.Plan.Users-t.Packages.Users)
		t.Deactivate = slices.Clone(active[:min(int64(len(active)), excess)])
	}
	q, err := svc.createQuote(ctx, company, "RENEW", t)
	if err != nil {
		return err
	}
	_, err = svc.confirm(ctx, company, q.ID)
	return err
}
func decode(body []byte, target any) bool {
	d := json.NewDecoder(bytes.NewReader(body))
	d.DisallowUnknownFields()
	return d.Decode(target) == nil && d.Decode(new(any)) == io.EOF
}

func decodeCommand(cmd *command) error {
	switch cmd.Resource {
	case "trial", "test/finish-trial":
		if len(cmd.Body) != 0 {
			return invalidRequest
		}
	case "quotes":
		if !decode(cmd.Body, &cmd.Quote) {
			return invalidRequest
		}
	case "orders":
		var req struct {
			ID uuid.UUID `json:"quote_id"`
		}
		if !decode(cmd.Body, &req) || req.ID == uuid.Nil {
			return invalidRequest
		}
		cmd.ID = req.ID
	case "orders/{id}":
		var err error
		cmd.ID, err = uuid.Parse(cmd.RawID)
		if err != nil || len(cmd.Body) != 0 {
			return invalidRequest
		}
	case "auto-renew":
		var req struct {
			Enabled *bool `json:"auto_renew"`
		}
		if !decode(cmd.Body, &req) || req.Enabled == nil {
			return invalidRequest
		}
		cmd.Enabled = req.Enabled
	default:
		return invalidRequest
	}
	return nil
}
func (e *apiError) Error() string { return e.Code }

func failure(status int, code, message string) error {
	return &apiError{Status: status, Code: code, Message: message}
}

var invalidRequest = failure(400, "VALIDATION_ERROR", "Проверьте параметры запроса")

// Не доверяем Host из HTTP-запроса. Проверяем адрес привязки сервера.
func testPayments(_ context.Context) bool {
	host, _, err := net.SplitHostPort(os.Getenv("BASE_URL"))
	return err == nil && net.ParseIP(host).IsLoopback() && os.Getenv("APP_ENV") == "local" && os.Getenv("BILLING_TEST_PAYMENTS") == "true"
}

func (s *Service) Run(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		if err := s.ProcessDue(ctx); err != nil && ctx.Err() == nil {
			log.Printf("billing maintenance: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Service) ProcessDue(ctx context.Context) error {
	cleanup := os.Getenv("BILLING_RETENTION_ENABLED") == "true"
	ids, err := s.repo.dueCompanies(ctx, testPayments(ctx), cleanup)
	if err != nil {
		return err
	}
	for _, company := range ids {
		err = s.repo.transaction(ctx, func(repo *Repository) error {
			auto, err := repo.tryLockSubscription(ctx, company)
			if isMissing(err) {
				return nil
			}
			if err != nil {
				return err
			}
			if err = repo.deactivateDue(ctx, company); err != nil {
				return err
			}
			if auto && testPayments(ctx) {
				if err = NewService(repo).renew(ctx, company); err != nil {
					return err
				}
			}
			if cleanup {
				return repo.purgeExpired(ctx, company)
			}
			return nil
		})
		if err != nil {
			log.Printf("billing maintenance %s: %v", company, err)
		}
	}
	return nil
}
func (s *Service) checkSeats(ctx context.Context, company uuid.UUID, t target, limit int64) error {
	active, selected, err := s.repo.seatCounts(ctx, company, t.Deactivate)
	if err != nil {
		return err
	}
	if selected != int64(len(t.Deactivate)) || selected != max(0, active-limit) {

		options, err := s.repo.seatOptions(ctx, company)
		if err != nil {
			return err
		}
		return &apiError{Status: 409, Code: "PLAN_DOWNGRADE_CONFLICT", Message: "Укажите сотрудников для освобождения недостающих мест",
			Details: map[string]any{"resource": "users", "current": active, "limit": limit, "required_deactivations": max(0, active-limit), "seat_options": options}}
	}
	return nil
}

func (s *Service) quote(ctx context.Context, company uuid.UUID, req QuoteRequest) (any, error) {
	r := req.Target
	p := r.Packages
	if p.Users == nil || p.Clients == nil || p.Pipelines == nil {
		return nil, invalidQuote()
	}
	return s.createQuote(ctx, company, req.Kind, target{r.PlanID, r.Cycle, packages{*p.Users, *p.Clients, *p.Pipelines}, r.Deactivate})
}

func pendingChange() error {
	return failure(409, "CHANGE_PENDING", "У компании уже есть ожидающее изменение подписки")
}

func (svc *Service) createQuote(ctx context.Context, company uuid.UUID, kind string, t target) (calculatedQuote, error) {
	var q calculatedQuote
	s, err := svc.repo.currentBilling(ctx, company)
	if err != nil {
		return q, err
	}
	if s.Blocked || (s.Scheduled != nil && kind != "RENEW") {
		return q, pendingChange()
	}
	catalog, err := svc.repo.tariffs(ctx)
	if err != nil {
		return q, err
	}
	index := slices.IndexFunc(catalog, func(p tariff) bool { return p.ID == t.PlanID })
	if index < 0 {
		return q, invalidQuote()
	}
	plan := catalog[index]
	price, err := plan.price(t)
	if err != nil {
		return q, err
	}
	c := calculation{Plan: plan, Status: s.Status}
	q = calculatedQuote{ID: uuid.New(), Target: t, Recurring: price, Effective: s.Now, ConfirmBefore: s.Now.Add(15 * time.Minute), Due: price, Remainder: price}
	capacity := plan.limits(t.Packages)
	switch s.Status {
	case "NO_SUBSCRIPTION", "TRIAL":
		if kind != "PURCHASE" {
			return q, invalidQuote()
		}
		if s.Status == "TRIAL" {
			if t.Packages != (packages{}) {
				return q, failure(409, "TRIAL_ADDONS_UNAVAILABLE", "Дополнительные пакеты недоступны на пробном периоде")
			}
			q.Effective = s.Ends
			if q.ConfirmBefore.After(s.Ends) {
				q.ConfirmBefore = s.Ends
			}
		}
	case "GRACE_PERIOD", "EXPIRED":
		if kind != "RENEW" {
			return q, invalidQuote()
		}
		if s.Status == "GRACE_PERIOD" {
			q.Effective = s.Ends
			if q.ConfirmBefore.After(s.Expires) {
				q.ConfirmBefore = s.Expires
			}
		}
	case "ACTIVE":
		if kind != "CHANGE" {
			return q, invalidQuote()
		}
		old := s.Active.Quote
		if t.PlanID == old.Target.PlanID && t.Cycle == old.Target.Cycle && t.Packages == old.Target.Packages {
			return q, invalidQuote()
		}
		if q.ConfirmBefore.After(s.Ends) {
			q.ConfirmBefore = s.Ends
		}
		if t.Cycle != old.Target.Cycle || price <= old.Recurring || !capacity.covers(s.Active.Plan.limits(old.Target.Packages)) || plan.Users < s.Active.Plan.Users {
			q.Due, q.Remainder = 0, 0
			q.Effective = s.Ends
			c.Scheduled = true
		} else {
			c.CycleStart = s.Active.CycleStart
			q.Ends = s.Ends
			remaining, period := s.Ends.Sub(s.Now), s.Ends.Sub(c.CycleStart)
			if period <= 0 || remaining > period {
				return q, invalidQuote()
			}
			q.Due = prorate(price-old.Recurring, remaining, period)
			q.Credit = prorate(old.Recurring, remaining, period)
			q.Remainder = q.Credit + q.Due
		}
	default:
		return q, invalidQuote()
	}
	if q.Ends.IsZero() {
		q.Ends = cycleEnd(q.Effective, t.Cycle)
		c.CycleStart = q.Effective
	}
	if err = svc.checkSeats(ctx, company, t, capacity.users); err != nil {
		return q, err
	}
	if s.Status != "TRIAL" {
		q.recommend(catalog, capacity)
	}
	c.Quote = q
	err = svc.repo.insertQuote(ctx, company, s.Revision, kind, c)
	return q, err
}

func (s *Service) order(ctx context.Context, company, id uuid.UUID) (any, error) {
	result, err := s.repo.order(ctx, company, id)
	if isMissing(err) {
		return nil, missingOrder()
	}
	return result, err
}

func missingOrder() error { return failure(404, "NOT_FOUND", "Заказ не найден") }

func staleQuote() error {
	return failure(409, "QUOTE_STALE", "Расчёт устарел, пересчитайте стоимость")
}

func (s *Service) cancelOrder(ctx context.Context, company, id uuid.UUID) (any, error) {
	updated, err := s.repo.cancelScheduled(ctx, company, id)
	if err != nil {
		return nil, err
	}
	if !updated {
		if _, err = s.order(ctx, company, id); err != nil {
			return nil, err
		}
		return nil, staleQuote()
	}
	return s.finishOrder(ctx, company, id)
}

func (s *Service) finishOrder(ctx context.Context, company, id uuid.UUID) (any, error) {
	if err := s.repo.incrementRevision(ctx, company); err != nil {
		return nil, err
	}
	return s.order(ctx, company, id)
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
func usage(base, additional, used int64) resourceUsage {
	return resourceUsage{base, additional, base + additional, used, max(0, base+additional-used), max(0, used-base-additional)}
}

func (s *Service) subscription(ctx context.Context, company uuid.UUID) (any, error) {
	snapshot, err := s.repo.subscriptionSnapshot(ctx, company)
	if err != nil {
		return nil, err
	}
	result := snapshot.Response
	result.TestPayments = testPayments(ctx)
	result.Access.CanManage = true
	if snapshot.Scheduled != nil {
		result.Scheduled, err = s.order(ctx, company, *snapshot.Scheduled)
		if err != nil {
			return nil, err
		}
	}
	for _, id := range []*uuid.UUID{snapshot.Current, snapshot.Prepaid} {
		if id == nil {
			continue
		}
		p, base, recurring, err := s.repo.period(ctx, company, *id)
		if err != nil {
			return nil, err
		}
		result.Recurring = recurring
		if id == snapshot.Prepaid {
			result.Prepaid = &p
			continue
		}
		result.Current = &p
		if result.Access.Status == "EXPIRED" {
			continue
		}
		used, err := s.repo.usageCounts(ctx, company)
		if err != nil {
			return nil, err
		}
		result.Usage = map[string]resourceUsage{
			"users":     usage(base.users, p.Packages.Users, used.users),
			"clients":   usage(base.clients, 1000*p.Packages.Clients, used.clients),
			"pipelines": usage(base.pipelines, p.Packages.Pipelines, used.pipelines),
		}
	}
	return result, nil
}

func (s *Service) payments(ctx context.Context, company uuid.UUID, cursor string, limit int) (any, error) {
	var lastTime *time.Time
	var lastID uuid.UUID
	if cursor != "" {
		invalid := failure(400, "VALIDATION_ERROR", "Некорректный курсор")
		data, err := base64.RawURLEncoding.DecodeString(cursor)
		if err != nil || len(data) != len(lastID) {
			return nil, invalid
		}
		copy(lastID[:], data)
		lastTime, err = s.repo.paymentTime(ctx, company, lastID)
		if isMissing(err) {
			return nil, invalid
		}
		if err != nil {
			return nil, err
		}
	}
	if limit < 1 || limit > 100 {
		return nil, failure(400, "VALIDATION_ERROR", "Некорректный размер страницы")
	}
	rows, err := s.repo.payments(ctx, company, lastTime, lastID, limit+1)
	if err != nil {
		return nil, err
	}
	page := paymentPage{Items: rows}
	if len(rows) > limit {
		page.Items = rows[:limit]
		page.Next = base64.RawURLEncoding.EncodeToString(page.Items[limit-1].ID[:])
	}
	return page, nil
}

func expired() error {
	return failure(403, "SUBSCRIPTION_EXPIRED", "Срок действия подписки закончился")
}

// finishTrialForTest advances only the authenticated company's local test scenario.
func (s *Service) finishTrialForTest(ctx context.Context, company uuid.UUID) (any, error) {
	if !testPayments(ctx) {
		return nil, failure(404, "NOT_FOUND", "Метод недоступен")
	}
	trial, now, err := s.repo.trialWindow(ctx, company)
	if isMissing(err) {
		return nil, failure(409, "TRIAL_TEST_NOT_AVAILABLE", "Пробный период уже завершён")
	}
	if err != nil {
		return nil, err
	}
	p, err := s.repo.lockPrepaid(ctx, company)
	hasPrepaid := err == nil
	if err != nil && !isMissing(err) {
		return nil, err
	}
	if hasPrepaid {
		found, err := s.repo.hasTestPayment(ctx, company, p.OrderID)
		if err != nil {
			return nil, err
		}
		if !found {
			return nil, failure(409, "TEST_PAYMENT_REQUIRED", "Перенести можно только период с тестовым платежом")
		}
	}
	if err = s.repo.shiftTrialToPast(ctx, company, trial); err != nil {
		return nil, err
	}
	if hasPrepaid {
		p.Calculation.CycleStart = now
		p.Calculation.Quote.Effective = now
		p.Calculation.Quote.Ends = cycleEnd(now, p.Cycle)
		if err = s.repo.movePrepaid(ctx, company, p); err != nil {
			return nil, err
		}
		if err = s.repo.deactivateDue(ctx, company); err != nil {
			return nil, err
		}
	}
	if err = s.repo.incrementRevision(ctx, company); err != nil {
		return nil, err
	}
	return s.subscription(ctx, company)
}
