# Примеры REST API RemoteAdmin

Начиная с v1.16.0 RemoteAdmin умеет отдавать состояние через локальный REST API.
Включите его в **Настройки → REST API** (по умолчанию `http://127.0.0.1:8087/`,
слушает только localhost). API работает и в фоне: `remoteadmin --scheduler-daemon`
(см. [Руководство](../manual.html) и раздел «REST API» ниже).

Коллекция Postman: [remoteadmin-postman_collection.json](remoteadmin-postman_collection.json)
(File → Import). Примеры для curl — ниже.

## Эндпоинты

| Метод | Путь | Назначение |
|---|---|---|
| GET | `/` | HTML-дашборд для браузера (мониторинг + журнал) |
| GET | `/api/status` | режим (gui/daemon), версия, число хостов |
| GET | `/api/hosts` | список хостов |
| GET | `/api/monitor` | последние метрики CPU/RAM/диск/load по каждому хосту |
| GET | `/api/journal?n=100` | последние события журнала (n = 1..500, по умолчанию 100) |
| GET | `/api/audit?n=100` | хвост журнала аудита |
| GET | `/metrics` | метрики в формате Prometheus (v1.18.0) |

## /api/status — состояние приложения

```bash
curl -s http://127.0.0.1:8087/api/status
```

```json
{
  "app": "RemoteAdmin",
  "version": "1.18.0",
  "mode": "gui",
  "gui_open": true,
  "hostname": "workstation",
  "time": "2026-12-09 14:10:00",
  "hosts": 3,
  "gui_up": true
}
```

`mode` принимает значения `gui` (открыто окно) и `daemon` (фоновый процесс
`--scheduler-daemon`, `gui_open: false`) — так внешние системы видят, «жива» ли
программа после закрытия окна.

## /api/hosts — список хостов

```bash
curl -s http://127.0.0.1:8087/api/hosts | jq
```

```json
[
  { "ip": "10.0.0.11", "name": "web-1", "group": "Прод", "env": "Продакшен" },
  { "ip": "10.0.0.12", "name": "", "group": "Тест", "env": "Тест" }
]
```

## /api/monitor — метрики хостов

```bash
curl -s http://127.0.0.1:8087/api/monitor | jq '.[] | {ip, online, cpu_pct, ram_pct, disk_pct, load1}'
```

```json
[
  {
    "ip": "10.0.0.11",
    "name": "web-1",
    "online": true,
    "cpu_pct": 12.4,
    "ram_pct": 55.9,
    "disk_pct": 71.2,
    "load1": 0.85,
    "kernel": "6.6.0-12-redos",
    "uptime": "18 дней 4 часа",
    "updates": "нет обновлений",
    "ts": 1765291800
  }
]
```

С v1.18.0 каждое измерение несёт `ts` (unix-время замера) — по нему строятся
временные ряды в Grafana/Infinity и проверяется «свежесть» данных.

**Частый сценарий** — список хостов, у которых диск занят больше 85%:

```bash
curl -s http://127.0.0.1:8087/api/monitor \
  | jq '.[] | select(.disk_pct > 85) | {ip, disk_pct}'
```

Опрос из cron с записью в CSV (снимок каждые 10 минут):

```bash
#!/bin/bash
# ~/bin/ra_snapshot.sh — снимок метрик RemoteAdmin
OUT=~/remoteadmin-snapshots/$(date +%F).csv
[ -f "$OUT" ] || echo "time;host;cpu;ram;disk;load" >> "$OUT"
curl -s http://127.0.0.1:8087/api/monitor \
  | jq -r '.[] | [.ts, .ip, .cpu_pct, .ram_pct, .disk_pct, .load1] | @csv' \
  | tr -d '"' >> "$OUT"
```

```cron
*/10 * * * *  user  ~/bin/ra_snapshot.sh
```

## /api/journal — журнал приложения

```bash
curl -s "http://127.0.0.1:8087/api/journal?n=20" | jq
```

```json
[
  { "time": "2026-12-09 14:02:11", "kind": "ok", "text": "✓ 10.0.0.11: uptime" },
  { "time": "2026-12-09 14:02:15", "kind": "cmd", "text": "▶ Запуск плейбука «Обновления»…" }
]
```

`kind`: `ok` (успех), `fail`/`err` (ошибка), `warn` (предупреждение), `cmd`
(команда), `accent` (акцент), `info`.

## /api/audit — аудит запусков

```bash
curl -s "http://127.0.0.1:8087/api/audit?n=10" | jq '.[] | {time, user, action, hosts, ok, fail}'
```

```json
[
  {
    "time": "2026-12-09 14:02:31",
    "user": "admin",
    "action": "Плейбук: Обновления",
    "hosts": ["10.0.0.11", "10.0.0.12"],
    "ok": 2,
    "fail": 0,
    "seconds": 41.5
  }
]
```

## /metrics — Prometheus (v1.18.0)

```bash
curl -s http://127.0.0.1:8087/metrics
```

```text
# HELP remoteadmin_host_cpu_percent CPU usage percent.
# TYPE remoteadmin_host_cpu_percent gauge
remoteadmin_host_cpu_percent{ip="10.0.0.11",name="web-1",group="Прод",env="Продакшен"} 12.4
remoteadmin_host_ram_percent{ip="10.0.0.11",name="web-1",group="Прод"} 55.9
remoteadmin_host_disk_percent{ip="10.0.0.11",name="web-1",group="Прод"} 71.2
remoteadmin_host_load1{ip="10.0.0.11",name="web-1"} 0.85
remoteadmin_host_up{ip="10.0.0.11"} 1
remoteadmin_hosts_online 1
remoteadmin_hosts_total 1
remoteadmin_build_info{version="1.18.0",mode="gui"} 1
```

Настройка сбора (prometheus.yml):

```yaml
scrape_configs:
  - job_name: remoteadmin
    scrape_interval: 15s
    static_configs:
      - targets: ["127.0.0.1:8087"]
```

После этого в Grafana добавьте data source **Prometheus** — и метрики RemoteAdmin
станут «родными»: тренды, алерты (`remoteadmin_host_disk_percent > 90`),
бар-гейджи по хостам. Готовый дашборд: [docs/grafana](grafana/).

## Безопасность

- По умолчанию API слушает только `127.0.0.1`; адрес меняется в настройках
  (осознанно — не открывайте на интерфейс, видимый из сети).
- API не отдаёт пароли, секреты и SSH-ключи — только состояние и метрики.
- Запросы не требуют авторизации: доступ к localhost = доступ на самой машине.

## REST API после закрытия окна

API живёт в процессе программы. Закрыли окно — запустите фоновый демон:

```bash
remoteadmin --scheduler-daemon &
```

Он продолжит опрашивать хосты, обновлять `/api/monitor`, `/api/journal`,
отправлять e-mail-алерты и выполнять cron-планировщик. В systemd это
услуга `remoteadmin-daemon` (см. руководство, глава «Планировщик»).
