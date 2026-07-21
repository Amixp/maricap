# MariCap

MariCap — Go-контроллер длительного анализа нагрузки MariaDB 10.6+ Galera
Cluster. Он собирает SQL и Linux-метрики, моделирует потерю одного узла,
рассчитывает безопасные лимиты и необходимые CPU/RAM/disk/network-ресурсы. По умолчанию
все операции read-only.

## Что рассчитывается

- `max_connections` по фактическому пику, весам трафика и худшему N-1 сценарию;
- memory-safe cap с учётом MariaDB RSS, остальных процессов, session buffers и
  30% запаса;
- `innodb_buffer_pool_size`, temporary table limits и Galera applier threads по
  совокупности counters и resource pressure;
- `gcache.size` из p95 скорости write-set, IST-окна и запаса;
- минимальные CPU cores, RAM, disk и network throughput для N-1;
- top query digests из Performance Schema без отправки SQL-текста во внешнее
  хранилище.

Каждая рекомендация содержит observed/recommended, формулу, reason, evidence,
severity и confidence. Текстовый отчёт — русский; JSON-схема и rule IDs
стабильны.

## Быстрый старт

Требуются Go 1.25+, Linux-узлы MariaDB и VictoriaMetrics (при его отказе
используется локальный SQLite fallback).

```bash
go build -trimpath -o maricap ./cmd/maricap
./maricap init --output maricap.yml
chmod 0600 maricap.yml
# заполните inventory, SQL/SSH credentials и known_hosts
./maricap discover --config maricap.yml
./maricap serve --config maricap.yml
```

После накопления обычного семидневного окна:

```bash
./maricap report --config maricap.yml --cluster production
./maricap report --config maricap.yml --cluster production --format json
./maricap plan --config maricap.yml --cluster production -o plan.json
```

## Хранение и отказоустойчивость

Каждый sample сначала атомарно сохраняется в SQLite WAL, затем отправляется
Prometheus remote-write в VictoriaMetrics. Неотправленные samples остаются в
очереди и повторно выгружаются несколькими bounded batch. При частичной истории
VictoriaMetrics отчёт объединяет её с локальным SQLite. По умолчанию SQLite
хранит raw 7 дней и почасовые digest 90 дней; VictoriaMetrics в готовом
Compose — 12 месяцев.

Counter rates вычисляются по дельтам без `FLUSH STATUS`, с пропуском reset и
длинных разрывов. Completeness берётся по худшему узлу, поэтому доступность
остальных участников не маскирует потерю истории одного node.

## Безопасное применение

Apply доступен только при `apply.enabled: true`, отдельных `apply_sql` и
`apply_ssh` users и точном `--confirm <plan_id>`. План фиксирует cluster UUID,
SHA-256 fingerprints, before/after, формулы и evidence.

Автоматизируются только allowlisted динамические параметры. Managed cnf
записывается атомарно, проверяется через `my_print_defaults`, `SET GLOBAL`
перечитывается. Ошибка откатывает узлы в обратном порядке. MariCap никогда не
автоматизирует restart, durability, quorum/topology, SST, GTID/binlog или
encryption.

## Документация

- [Эксплуатация](docs/operations.md)
- [Безопасность](docs/security.md)
- [Диагностика](docs/troubleshooting.md)
- [Архитектура](docs/superpowers/specs/2026-07-21-maricap-design.md)
- [Пример конфигурации](configs/maricap.example.yml)

Лицензия: MIT.
