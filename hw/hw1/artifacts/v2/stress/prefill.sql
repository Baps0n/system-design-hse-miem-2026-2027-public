-- Только для чистого тестового мероприятия. Продажи распределены между секторами по времени.
BEGIN;
SET LOCAL statement_timeout = '60s';
CREATE TEMP TABLE past ON COMMIT DROP AS
SELECT gen_random_uuid() AS hid, gen_random_uuid() AS oid, gen_random_uuid() AS uid,
       p.event_id, s.sector_id, s.id AS seat, (s.id-1)%1000 AS sold,
       round(p.base_price_minor * power(1.05::numeric, ((s.id-1)%1000)/50)) AS price
FROM seats s JOIN sector_pricing p ON p.sector_id = s.sector_id
WHERE p.event_id='10000000-0000-4000-8000-000000000001' AND (s.id-1)%1000 < :filled
ORDER BY sold, seat;
INSERT INTO holds(id,event_id,seat_id,user_id,status,expires_at,sector_id,sold_at_hold,price_step,price_minor)
SELECT hid,event_id,seat,uid,'confirmed',now(),sector_id,sold,sold/50,price FROM past ORDER BY sold,seat;
INSERT INTO orders(id,event_id,user_id,status,amount,idempotency_key)
SELECT oid,event_id,uid,'paid',price/100,oid::text FROM past;
INSERT INTO order_items SELECT oid,hid FROM past;
INSERT INTO payments(id,order_id,status,psp_ref,idempotency_key)
SELECT gen_random_uuid(),oid,'succeeded','fixture',oid::text FROM past;
INSERT INTO tickets(id,order_id,seat_id,code,event_id)
SELECT gen_random_uuid(),oid,seat,oid::text,event_id FROM past;
INSERT INTO notifications(id,user_id,order_id,kind,payload,status)
SELECT gen_random_uuid(),uid,oid,'tickets_issued',jsonb_build_object('order_id',oid),'sent' FROM past;
INSERT INTO catalog_seat_state(event_id,seat_id,sector_id,state,version)
SELECT event_id,seat,sector_id,'sold',sold+1 FROM past;
INSERT INTO catalog_sector_version(event_id,sector_id,version)
SELECT event_id,sector_id,count(*) FROM past GROUP BY 1,2
ON CONFLICT(event_id,sector_id) DO UPDATE SET version=excluded.version;
COMMIT;
ANALYZE;
