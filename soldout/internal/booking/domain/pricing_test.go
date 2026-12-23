package domain

import (
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/nikolaysavelev/soldout/internal/booking/api"
)

func TestQuote(t *testing.T) {
	sector := uuid.New()
	tariff := Tariff{200000, 50, 5}
	for sold, want := range map[int]int64{0: 200000, 49: 200000, 50: 210000, 51: 210000, 99: 210000, 100: 220500, 150: 231525, 200: 243101} {
		q, err := tariff.Quote(sector, sold)
		if err != nil || q.PriceMinor != want || q.PriceStep != sold/50 || q.SoldAtHold != sold || q.SectorID != sector {
			t.Errorf("S=%d: %+v, %v, ожидалось %d", sold, q, err, want)
		}
	}
}

func TestQuoteRoundOnce(t *testing.T) {
	q, err := (Tariff{3544727772, 50, 3}).Quote(uuid.New(), 550)
	if err != nil || q.PriceMinor != 4906732245 {
		t.Fatalf("цена на 11-й ступени: %+v %v", q, err)
	}
	// 10 × 1,05 = 10,5 → 11. При повторном округлении получилось бы 12 вместо 11.
	for _, sold := range []int{1, 2} {
		q, err := (Tariff{10, 1, 5}).Quote(uuid.New(), sold)
		if err != nil || q.PriceMinor != 11 {
			t.Errorf("S=%d: %+v %v", sold, q, err)
		}
	}
}

func TestInvalidQuote(t *testing.T) {
	for _, tc := range []struct {
		tariff Tariff
		sold   int
	}{
		{Tariff{0, 1, 1}, 0}, {Tariff{1, 0, 1}, 0}, {Tariff{1, 1, -1}, 0}, {Tariff{1, 1, 1}, -1},
		{Tariff{MaxAmountMinor, 1, 1}, 1}, {Tariff{1, 1, 1}, 3000}, {Tariff{1, 1, 100}, 100},
	} {
		if _, err := tc.tariff.Quote(uuid.New(), tc.sold); !errors.Is(err, api.ErrPricingUnavailable) {
			t.Errorf("%+v: %v", tc, err)
		}
	}
}
