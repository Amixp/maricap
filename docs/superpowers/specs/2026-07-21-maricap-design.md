# Архитектура MariCap

## Назначение

MariCap наблюдает за MariaDB 10.6+ Galera Cluster в течение длительного времени,
рассчитывает безопасные лимиты и требуемые ресурсы, выдаёт русский текстовый и
стабильный JSON-отчёт. Основной режим read-only. Опциональный apply ограничен
отдельным managed cnf-файлом и разрешёнными динамическими переменными.

## Архитектура

Единый Go-бинарник предоставляет команды `init`, `discover`, `serve`, `status`,
`report`, `plan`, `apply` и `rollback`. Controller опрашивает явные и найденные
узлы по SQL и SSH. Inventory содержит role и weight, необходимые для N-1
моделирования клиентских пулов.

Быстрые status/OS-метрики снимаются каждые 15 секунд. Top-N Performance Schema
digests и topology обновляются раз в 5 минут, growth — ежечасно. Controller не
выполняет `FLUSH STATUS`: скорости вычисляются по дельтам с распознаванием
рестартов и разрывов.

Bounded time series отправляются Prometheus remote-write в VictoriaMetrics OSS.
SQLite WAL хранит служебное состояние, 7 дней raw fallback и 90 дней почасовых
digest-агрегатов. SQL, schema/table names и digest text не отправляются в
VictoriaMetrics.

## Анализ

Обычный отчёт использует 7 дней истории, запас 30% и худший сценарий потери
одного узла. Соединения рассчитываются как
`ceil(max(observed peak, worst N-1 peak) / 0.70) + max(5, 2%)`, после чего
ограничиваются memory-safe cap. Остальные правила используют совокупность
нагрузки, давления ресурсов и version capabilities, а не одиночные проценты.

`gcache.size` рассчитывается из p95 скорости write-set, двухчасового IST-окна и
коэффициента 1.30. CPU, RAM, disk и network capacity рассчитываются как N-1 p99
потребность, делённая на 0.70. Вывод различает вертикальное усиление,
read/connection scaling и write bottleneck Galera.

## Безопасность изменений

`apply.enabled` по умолчанию выключен. `plan` фиксирует topology UUID,
fingerprints, значения before/after, формулы и preconditions. `apply` требует
точного plan ID, отдельной учётной записи и здорового Primary/Synced кластера.
Managed cnf записывается атомарно после backup и проверки парсинга; разрешённые
`SET GLOBAL` перечитываются. Ошибка откатывает уже изменённые узлы в обратном
порядке. Restart, durability, quorum/topology, SST, GTID/binlog и encryption не
автоматизируются.

## Эксплуатация

Поставляются статические Linux amd64/arm64 binaries, systemd unit и OCI Compose
с optional single-node VictoriaMetrics. UI и уведомления не входят в v1.
Открытые пароли разрешены в YAML только при правах `0600` и всегда редактируются
в диагностике.

