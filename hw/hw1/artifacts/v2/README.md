# HW1. Измерения V2 на стенде Lite

В [отчёте](../../SOLUTION.md) приведены выводы. Здесь собраны результаты для их проверки и команды для повторения двух основных сценариев.

## Результаты

| Что проверить | Данные |
|---|---|
| Нагрузка и ошибки | [Счётчики и вывод k6](k6.txt), [перцентили этапа 3](baseline/latency.csv), [неудачный пилот](pilot/extra-session/k6.txt) |
| Стоимость запросов | [pg_stat_statements и цены](postgres.txt), [EXPLAIN ANALYZE до и после](plans.txt) |
| Затраты CPU | [Сводка и профили pprof](cpu.txt) |
| Задержки по Tempo | [Медленные запросы](baseline/slow-spans.csv), [выборка hold и отказов](hold-spans.csv), полные трассы [pay до оптимизаций](baseline/trace-pay.json) и [hold после OPT-2](optimization/trace-hold.json) |
| Концентрация спроса, заполненность, конфликты и VACUUM | [Дополнительные измерения](experiments.txt) |
| Корректность | [Линтеры, тесты и I1–I8](checks.txt) |
| Эффект оптимизаций | [Данные этапа 4](optimization/all.csv), графики [успешных hold](optimization/hold.svg) и [отказов 409](optimization/conflict.svg) |

В CSV этапа 4 для прямого сравнения выбраны строки с `repeat=1` и `scenario=standard` или `held`. В каждом сценарии по 1 200 сессий, 1 440 успешных hold и 960 оплаченных заказов. В `held` каждая сессия дополнительно получает ожидаемый ответ 409 и повторяет попытку со свободным местом. Дополнительные прогоны исходной версии показывают разброс результатов. Профиль `full` означает заполненный стадион на том же стенде Lite.

- `calls` и `pair_sql_ms` относятся только к чтениям статуса и цены. Для исходной версии суммируются два запроса.
- `hold_reads_ms` и `conflict_reads_ms` — медианы суммы клиентских спанов чтения на один запрос. В [выборку](hold-spans.csv) попадал каждый 30-й ответ начиная с позиции 10. Успехи и отказы на этапе 4 отбирались отдельно.
- `counts_by_outcome` рассчитан по исходам и условию SQL. `index_scans` — разница снимков `idx_scan` частичного индекса продаж. Счётчик зависит от плана и момента обновления статистики. В планах для `held` места 999, 1000 и 900 соответственно свободны, удержаны и проданы.

## Повторение

Приложение — 2 CPU и 512 МиБ, PostgreSQL 17 — 1 CPU и 512 МиБ, основной пул PgBouncer — 20 соединений. Эмулятор PSP отвечает через 300 мс без отказов. Трассировка 100%. Каждая сборка проходит [один сценарий k6](../../../../soldout/k6/v2.js) на 4 000 свободных мест и один на 40 000 мест с [36 000 продаж](stress/prefill.sql) и [40 активными hold](conflicts/active.sql).

Из каталога `soldout` с готовыми локальными образами Lite, включая `soldout:lesson-4` с чекером V2, выполнить команды ниже. Нужны Docker Compose, Go, Python 3, patch, curl и свободные порты 18080 и 13200. На этапе 3 использовался Go 1.27.5, все версии этапа 4 собраны Go 1.27.4 для Linux arm64.

[Скрипт сборки](optimization/build.sh) использует временные копии исходников. Патчи восстанавливают [исходную версию](optimization/to-baseline.patch) и [OPT-1](optimization/to-opt1.patch) из итоговой OPT-2. [Скрипт измерения](measure.sh) запускает отдельный проект Compose и выводит путь к результатам во временном каталоге. В конце он снимает планы для [baseline](optimization/baseline.sql), [OPT-1](optimization/opt1.sql) или [OPT-2](optimization/opt2.sql) и [выгружает трассы](traces.py).

```bash
(
  set -eu
  export VERSION=hw1 STEP=v2 GOFLAGS=-buildvcs=false BUILDX_GIT_INFO=false GOVCS='*:off'
  unset V2_PREFILL V2_CONFLICT V2_IMAGE V2_VUS
  o=$(cd ../hw/hw1/artifacts/v2 && pwd)
  tmp=$(mktemp -d)
  docker tag soldout:lesson-4 soldout:hw1-v2-stage2
  for version in baseline opt1 opt2; do
    mkdir "$tmp/$version"
    cp -R cmd internal migrations seed tools go.mod go.sum "$tmp/$version/"
    (
      cd "$tmp/$version"
      if [ "$version" != opt2 ]; then patch -p0 < "$o/optimization/to-$version.patch"; fi
      bash "$o/optimization/build.sh" "$version"
    )
    V2_BUILD="$version" bash "$o/measure.sh" 20 60 50
    V2_BUILD="$version" V2_PREFILL=900 V2_CONFLICT=held bash "$o/measure.sh" 20 60 50
  done
)
```
