SELECT relpages,relallvisible,n_live_tup,n_dead_tup,autovacuum_count
FROM pg_class c JOIN pg_stat_user_tables s ON s.relid=c.oid WHERE c.relname='holds';
SET plan_cache_mode=force_generic_plan;
PREPARE pricing(uuid,uuid) AS
SELECT p.base_price_minor,p.step_size,p.step_percent,
 (SELECT count(*) FROM holds WHERE event_id=$1 AND sector_id=$2 AND status='confirmed')
FROM sector_pricing p WHERE p.event_id=$1 AND p.sector_id=$2;
EXPLAIN (ANALYZE, BUFFERS) EXECUTE pricing('10000000-0000-4000-8000-000000000001','30000000-0000-4000-8000-0000000003e9');
