#!/usr/bin/env bash
# Один прогон Lite. Образы и параметры описаны в README.md.
# Запуск из soldout: bash ../hw/hw1/artifacts/v2/measure.sh [сессий/с] [секунд] [доля первого сектора]
set -euo pipefail
export V2_BUILD=${V2_BUILD:-opt2}
case "$V2_BUILD" in baseline|opt1|opt2) ;; *) exit 2 ;; esac
export V2_IMAGE=${V2_IMAGE:-soldout:hw1-v2-local-$V2_BUILD}
rate=${1:-20}; sec=${2:-60}; share=${3:-50}
if ((sec < 12)); then echo "Для профилирования нужны хотя бы 12 секунд" >&2; exit 1; fi
export VERSION=hw1 STEP=v2 GOFLAGS=-buildvcs=false
export OTEL_NOISY_SAMPLER_ARG=1 OTEL_TRACES_SAMPLER_ARG=1 SEED_SEATS_PER_EVENT=4000
if [[ -n ${V2_PREFILL:-} ]]; then
  [[ $V2_PREFILL =~ ^(0|900)$ ]] || exit 2
  export SEED_SEATS_PER_EVENT=40000
fi
export PSP_FAIL_RATE=0 PSP_DELAY_MS=300 LOG_FORMAT=json
here=$(cd "$(dirname "$0")" && pwd)
D=$(mktemp -d "${TMPDIR:-/tmp}/hw1-v2-XXXXXXXX")
job_id=$(basename "$D" | tr '[:upper:]' '[:lower:]')
export COMPOSE_PROJECT_NAME="hw1$job_id"
export TEMPO_URL=http://127.0.0.1:13200
URL=http://127.0.0.1:18080
CF=$(mktemp /tmp/soldout-v2-XXXXXXXX)
COMPOSE="docker compose -p $COMPOSE_PROJECT_NAME -f $CF"
echo "Результаты: $D"
cleanup() {
  $COMPOSE down -v || true
  rm -f "$CF"
}
pg(){ $COMPOSE exec -T postgres psql -X -v ON_ERROR_STOP=1 -U soldout -d soldout "$@"; }
mk(){ make COMPOSE="$COMPOSE" PROFILES= "$@"; }
docker compose -f docker-compose.yml -f compose/lesson-02.yml -f compose/lesson-04.yml -f compose/lite.yml --profile load --profile tools config --format json | python3 -c '
import json,sys,os
d=json.load(sys.stdin)
if os.getenv("V2_IMAGE"):
 d["services"]["soldout"]["image"]=os.environ["V2_IMAGE"]
for k,v in d["services"].items():
 v.pop("ports",None)
 if "depends_on" in v:v["depends_on"]={x:y for x,y in v["depends_on"].items() if x in d["services"]}
 if k in ["soldout","tempo"]:
  port=8080 if k=="soldout" else 3200
  v["ports"]=["127.0.0.1:%s:%s"%(10000+port,port)]
print(json.dumps(d))' > "$CF"
trap cleanup EXIT
$COMPOSE up -d --no-build --wait
docker inspect --format '{{.Config.Image}} {{.Image}}' "$($COMPOSE ps -q soldout)" > "$D/image.txt"
curl -fsS "$URL/readyz" > "$D/ready.json"
curl --retry 10 --retry-delay 2 -fsS "$TEMPO_URL/ready"
pg -c "select version(); show shared_buffers; show max_connections; select count(*) as tariffs from sector_pricing; select count(*) as holds from holds" > "$D/before.txt"
test "$(pg -Atc 'select count(*) from holds')" = 0
if [[ -n ${V2_PREFILL:-} ]]; then
  pg -v filled="$V2_PREFILL" < "$here/stress/prefill.sql" >> "$D/before.txt"
  if [[ -n ${V2_CONFLICT:-} ]]; then
    [[ $V2_PREFILL == 900 && $V2_CONFLICT =~ ^(held|sold)$ ]] || exit 2
    pg < "$here/conflicts/active.sql" >> "$D/before.txt"
  fi
  pg -c "select count(*) as sold_before from holds where status='confirmed'" >> "$D/before.txt"
fi
mk invariants >> "$D/before.txt"
scans() {
  pg -Atc "SELECT idx_scan FROM pg_stat_user_indexes WHERE indexrelname='holds_confirmed_event_sector_idx'"
}
scans > "$D/counts.txt"
mk pg-reset
date -u > "$D/time.txt"
if [[ -n ${V2_PREFILL:-} ]]; then
  mkdir -p k6/results
  $COMPOSE --profile load run --rm --no-deps -T -e V2_RATE="$rate" -e V2_SECONDS="$sec" \
    -e V2_CONFLICT="${V2_CONFLICT:-}" -e V2_VUS="${V2_VUS:-120}" -e V2_PREFILL="$V2_PREFILL" k6 run --quiet --summary-export="/results/$job_id-summary.json" /scripts/v2.js > "$D/k6.txt" 2>&1 &
else
  mk v2 V2_RESULT="$job_id-summary.json" V2_RATE=$rate V2_SECONDS=$sec V2_HOT=$share > "$D/k6.txt" 2>&1 &
fi
job=$!
sleep 4
curl -fsS "$URL/debug/pprof/profile?seconds=$((sec-8))" -o "$D/cpu.pprof" &
prof=$!
sleep 5
mk pg-activity > "$D/pg-activity.txt"
mk pgbouncer-pools > "$D/pgbouncer.txt" || true
docker stats --no-stream --format '{{.Name}} {{.CPUPerc}} {{.MemUsage}}' |grep "^$COMPOSE_PROJECT_NAME-" > "$D/resources.txt"
wait $prof
status=0
wait "$job" || status=$?
date -u >> "$D/time.txt"
mv "k6/results/$job_id-summary.json" "$D/k6-summary.json"
mk pg-top > "$D/pg-top.txt"
pg -c "SELECT calls,total_exec_time,mean_exec_time,max_exec_time,rows,shared_blks_hit,shared_blks_read,query FROM pg_stat_statements WHERE query LIKE '/* booking.sector_pricing%' OR query LIKE '/* booking.seat_pricing%'; SELECT sum(total_exec_time) AS total_ms FROM pg_stat_statements WHERE query NOT LIKE '%pg_stat_statements%';" > "$D/pricing-stats.txt"
pg -c "select sector_id, count(*) as holds, count(*) filter(where status='confirmed') as sold,max(price_step) as max_observed_step, max(price_minor) as max_price from holds group by 1 order by 1; select sector_id,price_step,price_minor,count(*) from holds group by 1,2,3 order by 1,2" > "$D/prices.txt"
pg -At -F, -c "SELECT split_part(query,' ',2),calls,total_exec_time,mean_exec_time,shared_blks_hit,shared_blks_read FROM pg_stat_statements WHERE query LIKE '/* booking.seat_sold%' OR query LIKE '/* booking.sector_pricing%' OR query LIKE '/* booking.seat_pricing%' ORDER BY 1" > "$D/queries.csv"
go tool pprof -top -nodecount=40 "$D/cpu.pprof" > "$D/pprof-top.txt"
for i in {1..45}; do
  curl -fsS "$URL/metrics" |grep -E '^eventbus_(queue_depth|dropped_total)' > "$D/eventbus.txt"
  test "$(pg -Atc 'select count(*) from outbox')" = 0 && grep -q '^eventbus_queue_depth 0' "$D/eventbus.txt" && break
  sleep 2
done
sleep 1
scans >> "$D/counts.txt"
pg < "$here/optimization/$V2_BUILD.sql" > "$D/plan-after.txt"
pg -Atc "SELECT count(*) FROM outbox" > "$D/outbox.txt"
mk invariants > "$D/invariants.txt" || status=1
$COMPOSE logs --no-log-prefix soldout | python3 "$here/traces.py" "$D"
cat "$D/invariants.txt"
exit "$status"
