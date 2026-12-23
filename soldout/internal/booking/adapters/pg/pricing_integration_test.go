package pg_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	bookingpg "github.com/nikolaysavelev/soldout/internal/booking/adapters/pg"
	"github.com/nikolaysavelev/soldout/internal/booking/api"
	"github.com/nikolaysavelev/soldout/internal/booking/app"
	"github.com/nikolaysavelev/soldout/internal/booking/domain"
	"github.com/nikolaysavelev/soldout/internal/platform/db"
	"github.com/nikolaysavelev/soldout/internal/platform/outbox"
)

// Останавливаем реальную транзакцию pay после обновления первой позиции.
type pausedStore struct {
	app.Store
	updated chan struct{}
	resume  chan error
	once    sync.Once
}
type pausedTx struct {
	app.Tx
	gate *pausedStore
}

func (s *pausedStore) InTx(ctx context.Context, fn func(app.Tx) error) error {
	return s.Store.InTx(ctx, func(tx app.Tx) error { return fn(pausedTx{tx, s}) })
}
func (tx pausedTx) UpdateHold(ctx context.Context, h domain.Hold) error {
	if err := tx.Tx.UpdateHold(ctx, h); err != nil {
		return err
	}
	var err error
	tx.gate.once.Do(func() {
		close(tx.gate.updated)
		select {
		case err = <-tx.gate.resume:
		case <-ctx.Done():
			err = ctx.Err()
		}
	})
	return err
}

type recordingPSP struct {
	amount  atomic.Int64
	decline bool
}

func (p *recordingPSP) Charge(_ context.Context, r api.ChargeRequest) (api.ChargeResult, error) {
	p.amount.Store(r.AmountMinor)
	return api.ChargeResult{Succeeded: !p.decline}, nil
}

func TestSectorPricing(t *testing.T) {
	pool := testPool(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if err := db.Seed(ctx, pool, 3000, nil); err != nil {
		t.Fatal(err)
	}
	event := uuid.MustParse("10000000-0000-4000-8000-000000000001")
	venue := uuid.MustParse("20000000-0000-4000-8000-000000000001")
	catalog := fakeCatalog{event, venue}
	store := bookingpg.New(pool, bookingpg.WithOutbox(outbox.NewWriter(outbox.Options{})))
	psp := &recordingPSP{}
	service := func(repo app.Store, cat fakeCatalog, payment api.PaymentGateway) *app.Service {
		return app.New(repo, cat, fakeQueue{}, payment, fakeTickets{}, app.Options{}, slog.Default())
	}
	svc := service(store, catalog, psp)
	input := func(seat int64, user uuid.UUID) api.CreateHoldInput {
		return api.CreateHoldInput{EventID: event, SeatID: seat, UserID: user, AdmissionToken: "ok"}
	}
	hold := func(seat int64, user uuid.UUID, sold int, price int64) api.Hold {
		t.Helper()
		h, err := svc.CreateHold(ctx, input(seat, user))
		if err != nil {
			t.Fatal(err)
		}
		saved, err := store.GetHold(ctx, h.ID)
		if err != nil || saved.SoldAtHold != sold || saved.PriceStep != sold/50 || saved.PriceMinor != price || h.PriceMinor != price {
			t.Fatalf("место %d: %+v %v, ожидалось S=%d цена=%d", seat, saved, err, sold, price)
		}
		return h
	}
	order := func(user uuid.UUID, ids ...uuid.UUID) api.PayOrderInput {
		t.Helper()
		o, _, err := svc.CreateOrder(ctx, api.CreateOrderInput{HoldIDs: ids, UserID: user, IdempotencyKey: uuid.NewString()})
		if err != nil {
			t.Fatal(err)
		}
		return api.PayOrderInput{OrderID: o.ID}
	}
	// Подготавливаем границу 49 → 50 в двух независимых секторах.
	for _, offset := range []int64{0, 1000} {
		seat, _ := catalog.GetSeat(ctx, offset+1)
		_, err := pool.Exec(ctx, `/* test.pricing */
            INSERT INTO holds(id,event_id,sector_id,seat_id,user_id,status,expires_at,sold_at_hold,price_step,price_minor)
            SELECT gen_random_uuid(),$1,$2,$3::bigint+i,gen_random_uuid(),'confirmed',now(),i-1,0,200000
            FROM generate_series(1,49) i`, event, seat.SectorID, offset)
		if err != nil {
			t.Fatal(err)
		}
	}
	user := uuid.New()
	first := hold(50, user, 49, 200000)
	// Для занятых мест цена не нужна, хотя в секторе уже 49 продаж.
	firstSeat, _ := catalog.GetSeat(ctx, 50)
	for _, tc := range []struct {
		id     int64
		status api.HoldStatus
		sold   int
	}{
		{1, api.HoldConfirmed, 0},
		{50, api.HoldActive, 0},
		{51, "", 49},
	} {
		got, err := store.SeatPricing(ctx, event, firstSeat.SectorID, tc.id)
		if err != nil || got.Status != tc.status || got.Sold != tc.sold {
			t.Fatalf("место %d: %+v %v", tc.id, got, err)
		}
	}
	released := hold(51, user, 49, 200000)
	if err := svc.ReleaseHold(ctx, released.ID); err != nil {
		t.Fatal(err)
	}
	rejected := hold(52, user, 49, 200000)
	_, err := service(store, catalog, &recordingPSP{decline: true}).PayOrder(ctx, order(user, rejected.ID))
	if !errors.Is(err, api.ErrPaymentFailed) {
		t.Fatalf("отказ PSP: %v", err)
	}
	expired := hold(53, user, 49, 200000)
	if _, err := pool.Exec(ctx, "/* test.expire */ UPDATE holds SET expires_at=now() WHERE id=$1", expired.ID); err != nil {
		t.Fatal(err)
	}
	if released, err := store.ExpireHoldsBatch(ctx, time.Now().Add(time.Second), 10); err != nil || len(released) != 1 {
		t.Fatalf("истечение: %v %v", released, err)
	}

	// Снимки параллельных hold при незавершённой оплате, откате и commit.
	for idx, tc := range []struct {
		offset   int64
		count    int
		rollback bool
	}{
		{0, 2, true}, {0, 2, false}, {1000, 1, false},
	} {
		buyer := uuid.New()
		ids := []uuid.UUID{}
		for i := range tc.count {
			ids = append(ids, hold(tc.offset+60+int64(3*idx+i), buyer, 49, 200000).ID)
		}
		pay := order(buyer, ids...)
		gate := &pausedStore{Store: store, updated: make(chan struct{}), resume: make(chan error, 1)}
		done := make(chan error, 1)
		go func() { _, err := service(gate, catalog, psp).PayOrder(ctx, pay); done <- err }()
		select {
		case <-gate.updated:
		case err := <-done:
			t.Fatalf("преждевременный выход pay: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		// Вторая транзакция видит активный hold до commit оплаты.
		if _, err := svc.CreateHold(ctx, input(tc.offset+60+int64(3*idx), uuid.New())); !errors.Is(err, api.ErrSeatHeld) {
			t.Fatalf("место с незавершённой оплатой: %v", err)
		}
		start := tc.offset + 100
		if tc.rollback {
			start += 20
		}
		results := make(chan error, 8)
		for i := range 8 {
			go func() {
				h, err := svc.CreateHold(ctx, input(start+int64(i), uuid.New()))
				if err == nil {
					var saved domain.Hold
					saved, err = store.GetHold(ctx, h.ID)
					if err == nil && (saved.SoldAtHold != 49 || h.PriceMinor != 200000) {
						err = fmt.Errorf("видна незавершённая оплата: %+v", saved)
					}
				}
				results <- err
			}()
		}
		for range 8 {
			if err := <-results; err != nil {
				t.Fatal(err)
			}
		}
		if tc.rollback {
			abort := errors.New("тестовый откат")
			gate.resume <- abort
			if err := <-done; !errors.Is(err, abort) {
				t.Fatalf("откат: %v", err)
			}
			hold(150, uuid.New(), 49, 200000)
			continue
		}
		go func() { _, err := svc.PayOrder(ctx, pay); done <- err }()
		gate.resume <- nil
		for range 2 {
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		}
		hold(tc.offset+151, uuid.New(), 49+tc.count, 210000)
	}
	second := hold(51, user, 51, 210000)
	pay := order(user, first.ID, second.ID)
	paid, err := svc.PayOrder(ctx, pay)
	if err != nil || paid.AmountMinor != 410000 || psp.amount.Load() != 410000 {
		t.Fatalf("оплата: %+v %v", paid, err)
	}
	var amount int64
	if err := pool.QueryRow(ctx, `/* test.outbox */ SELECT (payload->>'amount_minor')::bigint FROM outbox WHERE aggregateid=$1`, paid.ID.String()).Scan(&amount); err != nil || amount != 410000 {
		t.Fatalf("outbox: %d %v", amount, err)
	}
	hold(1051, uuid.New(), 50, 210000)
	// На другом мероприятии с той же площадкой и сектором S начинается с нуля.
	other := uuid.MustParse("10000000-0000-4000-8000-000000000002")
	sector, _ := catalog.GetSeat(ctx, 1)
	if _, err := pool.Exec(ctx, `/* test.tariff */ INSERT INTO sector_pricing VALUES ($1,$2,12345,50,5)`, other, sector.SectorID); err != nil {
		t.Fatal(err)
	}
	var count int
	if got, err := store.SeatPricing(ctx, other, sector.SectorID, 1); err != nil || got.Sold != 0 || got.Status != "" || got.Tariff.BasePriceMinor != 12345 {
		t.Fatalf("другое мероприятие: %+v %v", got, err)
	}
	// Активное место, освобождение и повторное бронирование.
	busy := hold(2002, uuid.New(), 0, 200000)
	if _, err := svc.CreateHold(ctx, input(2002, uuid.New())); !errors.Is(err, api.ErrSeatHeld) {
		t.Fatalf("удержанное место: %v", err)
	}
	if err := svc.ReleaseHold(ctx, busy.ID); err != nil {
		t.Fatal(err)
	}
	hold(2002, uuid.New(), 0, 200000)
	empty, _ := catalog.GetSeat(ctx, 2001)
	if _, err := pool.Exec(ctx, "/* test.tariff */ DELETE FROM sector_pricing WHERE event_id=$1 AND sector_id=$2", event, empty.SectorID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateHold(ctx, input(2001, user)); !errors.Is(err, api.ErrPricingUnavailable) {
		t.Fatalf("нет тарифа: %v", err)
	}
	if _, err := svc.CreateHold(ctx, input(2002, uuid.New())); !errors.Is(err, api.ErrPricingUnavailable) {
		t.Fatalf("удержанное место без тарифа: %v", err)
	}
	if _, err := pool.Exec(ctx, "/* test.tariff */ DELETE FROM sector_pricing WHERE event_id=$1 AND sector_id=$2", event, sector.SectorID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateHold(ctx, input(1, uuid.New())); !errors.Is(err, api.ErrSeatSold) {
		t.Fatalf("проданное место без тарифа: %v", err)
	}
	if err := pool.QueryRow(ctx, "/* test.hold */ SELECT count(*) FROM holds WHERE seat_id=2001").Scan(&count); err != nil || count != 0 {
		t.Fatalf("создан hold без тарифа: %d %v", count, err)
	}
}
