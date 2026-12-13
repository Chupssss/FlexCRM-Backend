package billing

import (
	"math"
	"math/big"
	"time"
)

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
