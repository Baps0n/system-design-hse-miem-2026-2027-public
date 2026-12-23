package main

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/nikolaysavelev/soldout/internal/platform/db"
	"github.com/nikolaysavelev/soldout/migrations"
)

func TestPricingChecks(t *testing.T) {
	if testing.Short() {
		t.Skip("интеграционный тест: нужен Docker")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	pg, err := tcpostgres.Run(ctx, "postgres:17-alpine", tcpostgres.WithPassword("soldout"),
		testcontainers.WithWaitStrategy(wait.ForLog("database system is ready to accept connections").WithOccurrence(2)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pg.Terminate(context.Background()) })
	url, err := pg.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(ctx, url, slog.Default()); err != nil {
		t.Fatal(err)
	}
	pool, err := db.NewPool(ctx, url, db.PoolOptions{MaxConns: 3}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := db.Seed(ctx, pool, 3000, nil); err != nil {
		t.Fatal(err)
	}
	run := func(sql string) {
		t.Helper()
		if _, err := pool.Exec(ctx, "/* test.invariants */ "+sql); err != nil {
			t.Fatal(err)
		}
	}
	check := func(i7, i8 int) {
		t.Helper()
		for i, inv := range pricingChecks {
			var got int
			want := []int{i7, i8}[i]
			if err := pool.QueryRow(ctx, inv.sql).Scan(&got); err != nil || got != want {
				t.Fatalf("%s: нарушений %d, ожидалось %d, ошибка %v", inv.id, got, want, err)
			}
		}
	}
	run(`INSERT INTO holds(id,event_id,sector_id,seat_id,user_id,status,expires_at,sold_at_hold,price_step,price_minor)
        SELECT gen_random_uuid(),p.event_id,p.sector_id,1,gen_random_uuid(),'active',now()+interval '10 minutes',50,1,210000
        FROM sector_pricing p JOIN seats s ON s.sector_id=p.sector_id WHERE s.id=1;
        INSERT INTO orders(id,event_id,user_id,status,amount,idempotency_key)
        SELECT gen_random_uuid(),event_id,user_id,'pending',2100,'test' FROM holds;
        INSERT INTO order_items SELECT o.id,h.id FROM orders o CROSS JOIN holds h`)
	check(0, 0)
	run("UPDATE orders SET amount=2099.99")
	check(1, 0)
	run("UPDATE orders SET amount=2100; UPDATE holds SET price_minor=210001")
	check(1, 1)
	run("UPDATE holds SET price_minor=210000,price_step=0")
	check(0, 1)
	// Регрессия: округление степени 1,03 до умножения давало цену на копейку ниже.
	run(`UPDATE sector_pricing SET base_price_minor=3544727772, step_percent=3;
         UPDATE holds SET sold_at_hold=550, price_step=11, price_minor=4906732245;
         UPDATE orders SET amount=49067322.45`)
	check(0, 0)
	run("DELETE FROM sector_pricing")
	check(0, 1)
	// Переход с предыдущей схемы сохраняет договорную сумму старого заказа.
	for _, direction := range []string{"down", "up"} {
		sql, err := migrations.FS.ReadFile("0022_dynamic_pricing." + direction + ".sql")
		if err != nil {
			t.Fatal(err)
		}
		run(string(sql))
	}
	check(0, 0)
	run("DELETE FROM order_items")
	check(1, 0)
}
