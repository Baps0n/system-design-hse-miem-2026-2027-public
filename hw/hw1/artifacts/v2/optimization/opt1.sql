SET plan_cache_mode=force_generic_plan;
PREPARE pricing(uuid,uuid,bigint) AS /* booking.seat_pricing */
		SELECT coalesce(h.status, ''), coalesce(p.base_price_minor, 0),
		       coalesce(p.step_size, 0), coalesce(p.step_percent, 0),
		       CASE WHEN h.status IS DISTINCT FROM 'confirmed' AND p.event_id IS NOT NULL THEN
		           (SELECT count(*) FROM holds
		            WHERE event_id = $1 AND sector_id = $2 AND status = 'confirmed')
		       ELSE 0 END
		FROM (VALUES (1)) AS input(n)
		LEFT JOIN holds h ON h.event_id = $1 AND h.seat_id = $3
		    AND h.status IN ('active', 'confirmed')
		LEFT JOIN sector_pricing p ON p.event_id = $1 AND p.sector_id = $2;
EXPLAIN (ANALYZE, BUFFERS) EXECUTE pricing('10000000-0000-4000-8000-000000000001','30000000-0000-4000-8000-0000000003e9',999);
EXPLAIN (ANALYZE, BUFFERS) EXECUTE pricing('10000000-0000-4000-8000-000000000001','30000000-0000-4000-8000-0000000003e9',1000);
EXPLAIN (ANALYZE, BUFFERS) EXECUTE pricing('10000000-0000-4000-8000-000000000001','30000000-0000-4000-8000-0000000003e9',900);
