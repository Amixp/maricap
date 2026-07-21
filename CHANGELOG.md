# Журнал изменений

Все существенные изменения проекта документируются в этом файле.

Формат основан на Keep a Changelog, версии следуют Semantic Versioning.

## [Unreleased]

### Добавлено

- Начальный публичный каркас проекта MariCap под лицензией MIT.
- Согласованные архитектурная спецификация и план реализации.
- Версионированная YAML-конфигурация с безопасными defaults, проверкой прав
  `0600`, валидацией inventory и редактированием секретов.
- Начальный CLI-контракт и команда `maricap init`, создающая валидный пример
  конфигурации без перезаписи существующего файла.
- Стабильная JSON-модель рекомендаций с severity, confidence, evidence и
  классом изменения.
- Объединение явного inventory с seed-discovery, проверка согласованного
  `Primary/Synced` view и capability detection для MariaDB 10.6+.
- Read-only SQL collector для global variables/status, `wsrep_*` topology и
  ограниченного top-100 Performance Schema digests.
- SSH collector Linux-метрик с проверкой `known_hosts`, повторным использованием
  соединения, независимыми источниками `/proc`, PSI, cgroup, disk, network и
  filesystem и явными quality flags при частичном сборе.
- Публичный Go module исправлен на `github.com/amixp/maricap`.
- SQLite WAL-хранилище с идемпотентной raw-историей, retention, digest-агрегатами
  и атомарной очередью доставки.
- Prometheus remote-write и MetricsQL-клиент VictoriaMetrics с Snappy/protobuf,
  bounded labels и SQLite fallback при недоступности внешнего хранилища.
- Параллельный controller, сохраняющий данные здоровых источников при частичном
  отказе узла, и production runtime для SQL/SSH/storage wiring.
- Анализатор completeness/confidence, counter reset, weighted N-1 соединений,
  memory-safe cap, `gcache.size`, CPU/RAM/disk capacity, buffer pool, temporary
  tables и Galera flow control.
- Единый источник данных для русского текстового и стабильного JSON-отчёта с
  локальными top query digests.
- Неизменяемые планы с SHA-256 ID, topology/config fingerprints, отдельными
  apply-учётными данными, allowlist динамических параметров, атомарным managed
  cnf, проверкой Primary/Synced и обратным rollback с журналом `0600`.
- Рабочие команды `discover`, `serve`, `status`, `report`, `plan`, `apply` и
  `rollback` со стабильными exit-кодами; длительный runtime теперь собирает
  query digests и применяет raw/digest retention.
- Безопасность evidence усилена расчётом полноты по худшему узлу, чтобы отказ
  одного узла не скрывался данными оставшихся участников кластера.
- Health series `maricap_controller_node_up`, hardened systemd unit, статический
  OCI image, Compose с VictoriaMetrics 1.144.0 и годовым retention.
- CI для форматирования, unit/race/vet/staticcheck/govulncheck и статических
  Linux amd64/arm64 builds, Makefile и русские руководства по эксплуатации,
  безопасности и диагностике.
- Зависимости Prometheus protobuf и `x/crypto/ssh` обновлены до версий без
  вызываемых уязвимостей по `govulncheck`.
- Rule pack дополнен рекомендациями для thread/table caches,
  `innodb_io_capacity(_max)` и размера redo log; managed cnf сохраняет прежние
  allowlisted значения и не записывается для manual-only plan.
