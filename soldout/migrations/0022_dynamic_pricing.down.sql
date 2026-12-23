DROP INDEX holds_confirmed_event_sector_idx;
ALTER TABLE holds DROP CONSTRAINT holds_price_snapshot,
    DROP COLUMN legacy_price, DROP COLUMN price_minor, DROP COLUMN price_step,
    DROP COLUMN sold_at_hold, DROP COLUMN sector_id;
DROP TABLE sector_pricing;
