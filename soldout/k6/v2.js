// V2, FR-10–13. По умолчанию тестируем чистое мероприятие Lite.
import { check } from 'k6';
import exec from 'k6/execution';
import http from 'k6/http';
import { Counter, Rate, Trend } from 'k6/metrics';
import { BASE_URL, EVENT_ID, SEAT_MIN, SEATS_PER_EVENT, uuid, hold, createOrder, pay, tickets } from './lib.js';

const rate = Number(__ENV.V2_RATE || 20);
const seconds = Number(__ENV.V2_SECONDS || 60);
const share = Number(__ENV.V2_HOT || 50);
const total = rate * seconds;
// Для отдельной серии на стадионе нагрузка равномерно распределена по секторам.
// PREFILL — число занятых мест в начале каждого сектора из stress/prefill.sql.
const stadium = __ENV.V2_PREFILL !== undefined;
const filled = Number(__ENV.V2_PREFILL || 0);
const conflict = __ENV.V2_CONFLICT || '';
const sectors = SEATS_PER_EVENT / 1000;
if (conflict && (!['held', 'sold'].includes(conflict) || !stadium || filled !== 900 ||
    Math.ceil(total / (5 * sectors)) * 6 >= 1000 - filled)) {
  throw new Error('Для теста конфликтов нужны 900 продаж и резерв последнего места сектора');
}
if (stadium) {
  if (!Number.isInteger(sectors) || total % 5 || !Number.isInteger(filled) || filled < 0 ||
      Math.ceil(total / (5 * sectors)) * 6 > 1000 - filled) {
    throw new Error('Проверьте число сессий и свободных мест для серии V2');
  }
} else if (SEATS_PER_EVENT !== 4000 || !Number.isInteger(total) || total % 30 ||
    ![50, 100].includes(share) || total * share / 100 * 1.2 > 1000) {
  throw new Error('V2: нужны 4 сектора, число сессий кратно 30, доля 50/100%, до 1000 мест в секторе');
}

const errors5xx = new Rate('http_5xx');
const conflicts = new Counter('hold_conflicts');
const retries = new Counter('expected_conflicts');
const badPrice = new Counter('price_mismatch');
const badOrder = new Counter('order_amount_mismatch');
const badPayment = new Counter('payment_amount_mismatch');
const paidOrders = new Counter('paid_orders');
const soldSeats = new Counter('sold_seats');
const hot = new Trend('hold_hot', true);
const other = new Trend('hold_other', true);
const validPrices = new Set(Array.from({ length: 20 }, (_, k) => Math.round(200000 * 1.05 ** k)));

export const options = {
  scenarios: { v2: { executor: 'constant-arrival-rate', rate, timeUnit: '1s',
    duration: seconds + 's', preAllocatedVUs: stadium ? Number(__ENV.V2_VUS || 120) : 40, maxVUs: stadium ? 240 : 120 } },
  summaryTrendStats: ['avg', 'p(50)', 'p(95)', 'p(99)', 'max'],
  thresholds: {
    'http_req_duration{name:queue_join}': ['p(99)<=100'],
    'http_req_duration{name:hold}': ['p(99)<=500'],
    'http_req_duration{name:order}': ['p(99)<=500'],
    'http_req_duration{name:pay}': ['p(99)<=800'],
    'http_req_duration{name:tickets}': ['p(99)<=500'],
    ...(conflict ? { expected_conflicts: ['count==' + total],
      'http_req_duration{name:conflict}': ['p(99)<=500'] } : {}),
    dropped_iterations: ['count==0'], http_5xx: ['rate<0.01'],
    checks: ['rate==1'], hold_conflicts: ['count==0'],
    price_mismatch: ['count==0'], order_amount_mismatch: ['count==0'],
    payment_amount_mismatch: ['count==0'],
    paid_orders: ['count==' + (total * 4 / 5)], sold_seats: ['count==' + total],
  },
};

function ok(res, status, step) {
  errors5xx.add(res.status >= 500 && res.status < 600);
  return check(res, { [step + ' ' + status]: (r) => r.status === status });
}

export default function () {
  const i = exec.scenario.iterationInTest;
  // На правой границе окна k6 иногда запускает ещё одну итерацию.
  if (i >= total) return;
  // Чётные сессии идут в первый сектор, нечётные по кругу в остальные.
  const sector = stadium ? Math.floor(i / 5) % sectors : share === 100 || i % 2 === 0 ? 0 : 1 + Math.floor(i / 2) % 3;
  const local = stadium ? Math.floor(i / (5 * sectors)) * 5 + i % 5 : share === 100 ? i : Math.floor(i / (sector === 0 ? 2 : 6));
  // Пять сессий занимают шесть мест: два, одно, одно, одно, одно без оплаты.
  const kind = local % 5;
  const start = 6 * Math.floor(local / 5) + (kind === 0 ? 0 : kind + 1);
  const user = uuid();
  const admission = http.post(BASE_URL + '/v1/events/' + EVENT_ID + '/queue/join',
    JSON.stringify({ user_id: user }), { headers: { 'Content-Type': 'application/json' }, tags: { name: 'queue_join' } });
  if (!ok(admission, 200, 'join')) return;
  const token = admission.json('token');
  if (!check(token, { 'выдан допуск': Boolean })) return;

  // После ожидаемого 409 покупатель выбирает свободное место в том же секторе.
  if (conflict) {
    const seat = SEAT_MIN + sector * 1000 + (conflict === 'held' ? 999 : filled - 1);
    const attempt = http.post(BASE_URL + '/v1/holds',
      JSON.stringify({ event_id: EVENT_ID, seat_id: seat, user_id: user }), {
        headers: { 'X-Admission-Token': token, 'Content-Type': 'application/json' },
        tags: { name: 'conflict' },
      });
    if (!ok(attempt, 409, 'конфликт') ||
        !check(attempt, { 'причина конфликта': r => r.json('error.code') === 'seat_' + conflict })) return;
    retries.add(1);
  }
  const ids = [], seats = [];
  let amount = 0;
  for (let j = 0; j < (kind === 0 ? 2 : 1); j++) {
    // 137 взаимно просто с 1000. Перестановка не зависит от порядка исполнения VU.
    const offset = stadium ? filled + start + j : ((start + j) * 137) % 1000;
    const seat = SEAT_MIN + sector * 1000 + offset;
    const r = hold(user, token, seat);
    (sector === 0 ? hot : other).add(r.timings.duration);
    conflicts.add(Number(r.status === 409));
    if (!ok(r, 201, 'hold')) return;
    const h = r.json();
    const valid = validPrices.has(h.price_minor);
    badPrice.add(Number(!valid));
    if (!check(h, { 'hold с допустимой ценой': (v) => !!v.id && valid && v.seat_id === seat })) return;
    ids.push(h.id);
    seats.push(seat);
    amount += h.price_minor;
  }
  if (kind === 4) return;

  const o = createOrder(user, ids);
  if (!ok(o, 201, 'order')) return;
  const order = o.json();
  badOrder.add(Number(order.amount_minor !== amount));
  if (!check(order, { 'сумма заказа равна сумме hold': (v) => !!v.id && v.amount_minor === amount })) return;
  const p = pay(order.id, uuid());
  if (!ok(p, 200, 'pay')) return;
  const paid = p.json();
  badPayment.add(Number(paid.amount_minor !== amount));
  if (!check(paid, { 'заказ оплачен по исходной цене': (v) => v.status === 'paid' && v.amount_minor === amount })) return;
  paidOrders.add(1);
  soldSeats.add(ids.length);
  const t = tickets(user);
  if (!ok(t, 200, 'tickets')) return;
  check(t.json('tickets'), { 'получены билеты на все места заказа': (list) =>
    Array.isArray(list) && list.length === seats.length &&
    seats.every((seat) => list.some((v) => v.order_id === order.id && v.seat_id === seat)) });
}
