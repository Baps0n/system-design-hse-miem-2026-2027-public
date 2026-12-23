"""Из JSON-логов soldout на stdin выбрать запросы и получить трейсы из Tempo."""
import csv
import json
import os
import statistics
import sys
import time
import urllib.error
import urllib.request
from pathlib import Path

ROUTES = {
    'hold': '/v1/holds',
    'order': '/v1/orders',
    'pay': '/v1/orders/{id}/pay',
    'join': '/v1/events/{id}/queue/join',
    'tickets': '/v1/users/{id}/tickets',
}


def trace(trace_id, attempts=1):
    url = os.environ['TEMPO_URL'] + '/api/v2/traces/' + trace_id
    for attempt in range(attempts):
        if attempt:
            time.sleep(2)
        try:
            with urllib.request.urlopen(url, timeout=8) as response:
                return json.load(response)
        except (ValueError, urllib.error.URLError) as exc:
            if attempt == attempts - 1:
                print(trace_id, exc, file=sys.stderr)
    return None


def duration(spans, name):
    return sum(int(s['endTimeUnixNano']) - int(s['startTimeUnixNano'])
               for s in spans if s['name'] == name) / 1e6


out = Path(sys.argv[1])
logs = []
for line in sys.stdin:
    try:
        row = json.loads(line)
    except ValueError:
        continue
    if row.get('route') in ROUTES.values() and 'duration_ms' in row:
        logs.append(row)

pricing_span = ('booking.seat_pricing' if os.getenv('V2_BUILD') in ('opt1','opt2')
                else 'booking.sector_pricing')
all_holds = [x for x in logs if x['route'] == ROUTES['hold']]
holds = [x for x in all_holds if int(x['status']) == 201] if os.getenv('V2_BUILD') else all_holds
# Нумерация с 0. Отбираем по порядку завершения, без сортировки по времени ответа.
with (out / 'hold-spans.csv').open('w', newline='') as f:
    writer = csv.writer(f, lineterminator='\n')
    writer.writerow(['position','trace_id','hold_ms','pricing_ms','insert_ms','commit_ms','acquire_ms'] + (['seat_ms'] if os.getenv('V2_BUILD') else []))
    for idx in range(10, len(holds) - 20, 30):
        tid = holds[idx]['trace_id']
        data = trace(tid)
        if not data:
            continue
        spans = [s for b in data['trace']['resourceSpans']
                 for group in b['scopeSpans'] for s in group['spans']]
        names = ('POST /v1/holds', pricing_span, 'booking.insert_hold',
                 'sql.commit', 'pgx.acquire')
        if os.getenv('V2_BUILD'):
            names += ('booking.seat_sold',)
        writer.writerow([idx, tid] + [duration(spans, name) for name in names])

slowest = max(logs, key=lambda x: x['duration_ms'])
with (out / 'server.csv').open('w', newline='') as f:
    writer = csv.writer(f, lineterminator='\n')
    writer.writerow(['step', 'requests', 'median_ms', 'max_ms', 'trace_id'])
    for step, route in ROUTES.items():
        rows = [x for x in logs if x['route'] == route]
        top = max(rows, key=lambda x: x['duration_ms'])
        writer.writerow([step, len(rows), statistics.median(r['duration_ms'] for r in rows),
                         top['duration_ms'], top['trace_id']])
        if step in ('hold', 'order', 'pay') or top == slowest:
            data = trace(top['trace_id'], attempts=4)
            if not data:
                raise RuntimeError(f"В Tempo нет трейса {top['trace_id']}")
            (out / f'trace-{step}.json').write_text(json.dumps(data, ensure_ascii=False, indent=2) + '\n')

if os.environ.get('V2_CONFLICT'):
    rejected = [row for row in all_holds if int(row['status']) == 409]
    with (out / 'conflict-spans.csv').open('w', newline='') as f:
        writer = csv.writer(f, lineterminator='\n')
        writer.writerow(['position', 'trace_id', 'hold_ms', 'seat_ms', 'pricing_ms', 'insert_ms', 'rollback_ms'])
        for idx in range(10, len(rejected), 30):
            tid = rejected[idx]['trace_id']
            data = trace(tid, attempts=3)
            if not data:
                continue
            spans = [s for b in data['trace']['resourceSpans']
                     for group in b['scopeSpans'] for s in group['spans']]
            names = ('POST /v1/holds', 'booking.seat_sold', pricing_span,
                     'booking.insert_hold', 'sql.rollback')
            writer.writerow([idx, tid] + [duration(spans, name) for name in names])
            if not (out / 'trace-conflict.json').exists():
                (out / 'trace-conflict.json').write_text(json.dumps(data, ensure_ascii=False, indent=2) + '\n')
