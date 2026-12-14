package billing

import (
	"math"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestBillingPrices(t *testing.T) {
	start := tariff{ID: uuid.New(), Users: 3, Clients: 1000, Pipelines: 5, Monthly: 99000, UserFee: 39000, ClientFee: 29000, PipelineFee: 19000}
	team := tariff{ID: uuid.New(), Users: 10, Clients: 10000, Pipelines: 10, Monthly: 249000, UserFee: 29000, ClientFee: 19000, PipelineFee: 15000}
	selected := target{PlanID: start.ID, Cycle: "YEARLY", Packages: packages{Users: 2, Clients: 2, Pipelines: 2}}
	total, err := start.price(selected)
	if err != nil || total != 2730000 {
		t.Fatalf("annual cost with extras: %d, %v", total, err)
	}
	q := calculatedQuote{Target: selected, Recurring: total}
	q.recommend([]tariff{start, team}, start.limits(selected.Packages))
	if q.Recommended == nil || q.Recommended.PlanID != team.ID || q.Cost != 2490000 {
		t.Fatalf("expected TEAM recommendation: %+v", q)
	}
	start.Monthly = math.MaxInt64
	if _, err = start.price(selected); err == nil {
		t.Fatal("annual price overflow accepted")
	}
}

func TestBillingProration(t *testing.T) {
	for _, test := range []struct{ amount, remaining, total, want int64 }{
		{150000, 10, 30, 50000}, {39000, 10, 30, 13000}, {1, 1, 2, 1}, {math.MaxInt64, 1, 2, 1 << 62},
	} {
		if got := prorate(test.amount, time.Duration(test.remaining)*24*time.Hour, time.Duration(test.total)*24*time.Hour); got != test.want {
			t.Errorf("%+v: got %d", test, got)
		}
	}
}

func TestBillingCalendar(t *testing.T) {
	start := time.Date(2028, 1, 31, 12, 30, 0, 0, time.UTC)
	feb := cycleEnd(start, "MONTHLY")
	if feb != time.Date(2028, 2, 29, 12, 30, 0, 0, time.UTC) || cycleEnd(feb, "YEARLY") != time.Date(2029, 2, 28, 12, 30, 0, 0, time.UTC) {
		t.Fatal("calendar boundary")
	}
}
