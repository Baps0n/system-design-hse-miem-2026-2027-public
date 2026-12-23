package domain

import (
	"math/big"

	"github.com/google/uuid"

	"github.com/nikolaysavelev/soldout/internal/booking/api"
)

// MaxAmountMinor — предел orders.amount numeric(12,2) в копейках.
const MaxAmountMinor int64 = 999_999_999_999

type Tariff struct {
	BasePriceMinor        int64
	StepSize, StepPercent int
}

// SeatPricing — состояние места и данные цены в одном снимке БД.
// Пустой статус означает свободное место, нулевая базовая цена — отсутствие тарифа.
// Sold определено только для свободного места с тарифом.
type SeatPricing struct {
	Status api.HoldStatus
	Tariff Tariff
	Sold   int
}

// Quote — условия покупки на момент бронирования.
type Quote struct {
	SectorID              uuid.UUID
	SoldAtHold, PriceStep int
	PriceMinor            int64
}

// Quote вычисляет цену точно, округляя половину копейки вверх только в конце.
func (t Tariff) Quote(sector uuid.UUID, sold int) (Quote, error) {
	if t.BasePriceMinor <= 0 || t.StepSize <= 0 || t.StepPercent <= 0 || sold < 0 {
		return Quote{}, api.ErrPricingUnavailable
	}
	step := sold / t.StepSize
	// Даже 1 копейка при росте на 1% за 3000 шагов выходит за предел numeric(12,2).
	if step >= 3000 {
		return Quote{}, api.ErrPricingUnavailable
	}
	n := big.NewInt(int64(step))
	factor := new(big.Int).Add(big.NewInt(100), big.NewInt(int64(t.StepPercent)))
	num := new(big.Int).Exp(factor, n, nil)
	num.Mul(num, big.NewInt(t.BasePriceMinor))
	den := new(big.Int).Exp(big.NewInt(100), n, nil)
	num.Add(num, new(big.Int).Rsh(den, 1))
	num.Quo(num, den)
	if !num.IsInt64() || num.Int64() > MaxAmountMinor {
		return Quote{}, api.ErrPricingUnavailable
	}
	return Quote{SectorID: sector, SoldAtHold: sold, PriceStep: step, PriceMinor: num.Int64()}, nil
}
