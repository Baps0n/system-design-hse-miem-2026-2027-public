-- Для обоих прогонов. Последнее место каждого сектора занято до конца теста.
BEGIN;
WITH added AS (
  INSERT INTO holds(id,event_id,seat_id,user_id,status,expires_at,sector_id,sold_at_hold,price_step,price_minor)
  SELECT gen_random_uuid(),p.event_id,s.id,gen_random_uuid(),'active',now()+interval '10 minutes',
         p.sector_id,900,18,round(p.base_price_minor * power(1.05::numeric,18))
  FROM sector_pricing p JOIN seats s ON s.sector_id=p.sector_id
  WHERE p.event_id='10000000-0000-4000-8000-000000000001' AND s.id%1000=0
  RETURNING event_id,seat_id,sector_id
)
INSERT INTO catalog_seat_state(event_id,seat_id,sector_id,state,version)
SELECT event_id,seat_id,sector_id,'held',901 FROM added;
UPDATE catalog_sector_version SET version=901 WHERE event_id='10000000-0000-4000-8000-000000000001';
COMMIT;
