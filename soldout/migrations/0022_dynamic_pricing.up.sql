-- 0022 (V2). Тариф действует для одного мероприятия и сектора.
CREATE TABLE sector_pricing (
    event_id uuid NOT NULL,
    sector_id uuid NOT NULL,
    base_price_minor bigint NOT NULL CHECK (base_price_minor BETWEEN 1 AND 999999999999),
    step_size integer NOT NULL CHECK (step_size > 0),
    step_percent integer NOT NULL CHECK (step_percent > 0),
    PRIMARY KEY (event_id, sector_id)
);
COMMENT ON TABLE sector_pricing IS 'booking: тарифы секторов в копейках, фиксируются до открытия продаж';

-- Однократный перенос каталога, как в 0012. При работе приложения сектор приходит через catalog/api.
INSERT INTO sector_pricing (event_id, sector_id, base_price_minor, step_size, step_percent)
SELECT e.id, s.id, 200000, 50, 5 FROM events e JOIN sectors s ON s.venue_id = e.venue_id;

ALTER TABLE holds
    ADD COLUMN sector_id uuid,
    ADD COLUMN sold_at_hold integer CHECK (sold_at_hold >= 0),
    ADD COLUMN price_step integer CHECK (price_step >= 0),
    ADD COLUMN price_minor bigint CHECK (price_minor BETWEEN 1 AND 999999999999),
    ADD COLUMN legacy_price boolean NOT NULL DEFAULT false;

-- До V2 все позиции заказа стоили одинаково. Для hold без заказа берём
-- прежний тариф lesson-5 (при иной конфигурации задать soldout.legacy_price_minor).
-- Исторические число продаж и ступень неизвестны, оставляем NULL.
WITH prices AS (
    SELECT oi.hold_id, o.amount * 100 / count(*) OVER (PARTITION BY o.id) AS price
    FROM order_items oi JOIN orders o ON o.id = oi.order_id
), previous AS (
    SELECT h.id, s.sector_id, p.price
    FROM holds h JOIN seats s ON s.id = h.seat_id
    LEFT JOIN (SELECT hold_id, max(price) AS price FROM prices GROUP BY hold_id) p ON p.hold_id = h.id
)
UPDATE holds h SET sector_id = prev.sector_id, legacy_price = true,
    price_minor = coalesce(prev.price, current_setting('soldout.legacy_price_minor', true)::bigint, 500000)
FROM previous prev WHERE prev.id = h.id;

ALTER TABLE holds
    ALTER COLUMN sector_id SET NOT NULL,
    ALTER COLUMN price_minor SET NOT NULL,
    ADD CONSTRAINT holds_price_snapshot CHECK (
        (legacy_price AND sold_at_hold IS NULL AND price_step IS NULL) OR
        (NOT legacy_price AND sold_at_hold IS NOT NULL AND price_step IS NOT NULL)
    );

CREATE INDEX holds_confirmed_event_sector_idx ON holds (event_id, sector_id)
    WHERE status = 'confirmed';
