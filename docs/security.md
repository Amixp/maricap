# Модель безопасности

MariCap по умолчанию выполняет только `SELECT`, `SHOW GLOBAL VARIABLES`,
`SHOW GLOBAL STATUS`, чтение Performance Schema и фиксированный набор Linux
команд по SSH. Collector никогда не выполняет `FLUSH STATUS`.

## Секреты и транспорт

- YAML обязан иметь права не шире `0600`, иначе запуск прекращается.
- Пароли и tokens редактируются в диагностическом представлении конфигурации.
- Для SSH обязателен отдельный `known_hosts`; `InsecureIgnoreHostKey` не
  используется.
- Для внешних сетей задайте TLS в MariaDB и HTTPS/auth для VictoriaMetrics.
- Не включайте конфигурацию, private keys, plan journal и SQLite в образы,
  git или общедоступные backup.

## Разделение прав

Observer и apply — разные SQL/SSH users. Apply отключён до
`apply.enabled: true`. Для MariaDB 10.6 право менять большинство global variables
обычно требует административной привилегии (`SUPER`); ограничьте source host и
не используйте эту учётную запись в collector.

Для SSH выдавайте passwordless sudo только бинарникам, используемым managed
file workflow: `test`, `sha256sum`, `cp`, `chmod`, `install`, `mv`, `sync`,
`my_print_defaults`, `rm`. Проверяйте фактические пути этих программ на целевом
дистрибутиве и по возможности ограничьте sudoers каталогом
`/etc/my.cnf.d/z99-maricap.cnf` и `/var/tmp/maricap-*`.

## Граница автоматизации

Allowlist включает только динамические capacity/cache параметры. Durability,
quorum/topology, SST, GTID/binlog, encryption и restart не применяются
автоматически. `gcache.size` выводится как restart-required manual change.

Перед записью все узлы должны одновременно пройти проверку неизменившегося
SHA-256 fingerprint, cluster UUID, membership, effective values, checksum
backup-файла и состояния
`Primary/Synced`; план старше 24 часов отклоняется. Managed cnf проверяется во
временном файле, синхронизируется и устанавливается atomic rename; значение
`SET GLOBAL` перечитывается. Любая ошибка запускает обратный rollback.
