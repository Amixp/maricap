# Эксплуатация MariCap

## Подготовка

MariCap поддерживает Linux и MariaDB 10.6+. Для расчёта N-1 в inventory должны
быть перечислены все узлы, их роли (`read`, `write`, `both`) и относительные
веса клиентского трафика. Один seed без полного `nodes` подходит только для
`discover`, но не для длительного анализа.

Создайте конфигурацию и обязательно ограничьте доступ:

```bash
install -d -m 0700 /etc/maricap /var/lib/maricap
maricap init --output /etc/maricap/maricap.yml
chmod 0600 /etc/maricap/maricap.yml
maricap discover --config /etc/maricap/maricap.yml
```

Для observer SQL-пользователя нужны чтение global status/variables и digest:

```sql
CREATE USER 'maricap_observer'@'10.%' IDENTIFIED BY 'replace-me';
GRANT PROCESS, REPLICATION CLIENT ON *.* TO 'maricap_observer'@'10.%';
GRANT SELECT ON performance_schema.* TO 'maricap_observer'@'10.%';
```

SSH-host keys заранее добавляются в отдельный `known_hosts`; отключение их
проверки не поддерживается.

## Длительный сбор и отчёт

```bash
maricap serve --config /etc/maricap/maricap.yml
maricap status --config /etc/maricap/maricap.yml
maricap report --config /etc/maricap/maricap.yml --cluster production
maricap report --config /etc/maricap/maricap.yml --cluster production --format json
```

Raw history хранится локально 7 дней, query digest — 90 дней. Внешняя история
пишется Prometheus remote-write в VictoriaMetrics. При её недоступности samples
остаются в SQLite и повторно отправляются следующими циклами. Отчёт объединяет
частичную внешнюю историю с SQLite; `status` показывает `remote_write_error`,
пока очередь не начнёт успешно выгружаться.

План требует минимум 24 часа и не менее 80% samples на худшем узле и отдельно
проверяет полноту метрик каждого автоматизируемого правила. Для
репрезентативного production-решения используйте обычное окно 7 дней, включая
пики и регламентные операции.

## Systemd

Установите бинарник, создайте системного пользователя и скопируйте unit:

```bash
useradd --system --home /var/lib/maricap --shell /usr/sbin/nologin maricap
install -o root -g root -m 0755 maricap /usr/local/bin/maricap
install -o root -g root -m 0644 deploy/maricap.service /etc/systemd/system/maricap.service
chown -R maricap:maricap /var/lib/maricap
systemctl daemon-reload
systemctl enable --now maricap
journalctl -u maricap -f
```

## Compose

Compose включает VictoriaMetrics с retention 12 месяцев. До запуска создайте
каталоги, конфигурацию и SSH-файлы, доступные UID 65532 контейнера:

```bash
mkdir -p state/maricap state/victoria-metrics state/ssh
cp configs/maricap.example.yml configs/maricap.yml
chmod 0600 configs/maricap.yml state/ssh/id_ed25519 state/ssh/known_hosts
sudo chown -R 65532:65532 configs/maricap.yml state/maricap state/ssh
chmod 0700 state/maricap state/ssh
podman compose up -d --build
```

В контейнерной конфигурации задайте
`storage.victoriametrics_url: http://victoria-metrics:8428`.

## План и применение

Сначала сформируйте и просмотрите plan. Его ID меняется при любом изменении:

```bash
maricap plan --config /etc/maricap/maricap.yml --cluster production -o plan.json
maricap apply --config /etc/maricap/maricap.yml --plan plan.json \
  --confirm 'sha256:...'
```

Apply должен быть явно включён и использует отдельные `apply_sql`/`apply_ssh`
учётные записи. План действует 24 часа; более старый план нужно сформировать
заново. Apply не перезапускает MariaDB. При ошибке текущий и уже изменённые
узлы откатываются в обратном порядке. Для ручного отката успешного применения:

```bash
maricap rollback --config /etc/maricap/maricap.yml \
  --journal plan.json.journal.json --confirm 'sha256:...'
```

Резервные managed-файлы остаются на узлах до rollback; после проверки результата
их можно удалить в рамках локальной политики хранения.

## Exit-коды

| Код | Значение |
|---:|---|
| 0 | успех |
| 1 | внутренняя ошибка runtime |
| 2 | конфигурация |
| 3 | SQL/SSH connectivity или нездоровый узел |
| 4 | недостаточные evidence/history |
| 5 | повреждённый или устаревший план |
| 6 | apply/rollback |
