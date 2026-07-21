# Диагностика

## Конфигурация отклонена

Сообщение про `0600` означает, что secrets доступны группе или другим users:

```bash
chmod 0600 /etc/maricap/maricap.yml
```

При `known_hosts path is required` создайте отдельный файл с помощью
`ssh-keyscan`, а fingerprint подтвердите по независимому каналу до установки.

## Нет истории для отчёта

Проверьте `maricap status`, доступность VictoriaMetrics и наличие SQLite:

```bash
maricap status --config /etc/maricap/maricap.yml
ls -l /var/lib/maricap/maricap.db*
curl -fsS http://127.0.0.1:8428/health
```

После первого запуска нужно накопить данные. Plan намеренно отклоняет окно
короче 24 часов или completeness ниже 80% на любом узле.

## Digests пусты

Проверьте `performance_schema=ON`, grants на `performance_schema` и наличие
строк в `events_statements_summary_by_digest`. MariCap не выполняет reset этих
counters. Digest text хранится только в локальном SQLite, не в VictoriaMetrics.

## Частичный SSH-сбор

Quality flags в samples показывают недоступный источник. Проверьте наличие
`/proc/pressure`, cgroup v1/v2, права чтения `/proc`, `df` и имя процесса
MariaDB. Отсутствие PSI на старом kernel не должно останавливать SQL-сбор.

## Plan stale или UUID изменился

Не обходите проверку. Снова выполните `status`/`discover`, выясните причину
смены topology или managed-файла и сформируйте новый plan. Ручное редактирование
managed cnf после plan намеренно блокирует apply.

## Apply откатился

Проверьте JSON journal и логи всех узлов. Частые причины: недостаточные SQL
grants, sudoers, отсутствие `my_print_defaults`, расхождение read-back значения,
переход узла из `Synced`. Пока причина не устранена, повторно не применяйте plan.

MariCap не рестартует MariaDB. Параметры с `restart_required` выполняются
оператором через штатный rolling maintenance с проверкой quorum и IST/SST.
