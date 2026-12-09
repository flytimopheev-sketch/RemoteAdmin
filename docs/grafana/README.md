# Дашборд Grafana для RemoteAdmin

Готовый дашборд «RemoteAdmin — мониторинг хостов» для Grafana.
Сборка по предложению пользователя (пункт 4): **Grafana + Infinity Data Source**
на базе JSON API RemoteAdmin + **нативные метрики Prometheus** (`/metrics`, v1.18.0).

## Что на дашборде

| Панель | Данные | Датасорс |
|---|---|---|
| Хосты — состояние (таблица с гейджами CPU/RAM/диск, статус онлайн) | `/api/monitor` | Infinity |
| RemoteAdmin — приложение (версия, режим gui/daemon, хостов) | `/api/status` | Infinity |
| Журнал — последние события | `/api/journal?n=30` | Infinity |
| Онлайн хосты (stat) | `sum(remoteadmin_host_up)` | Prometheus |
| CPU / RAM / Диски по хостам (бар-гейджи) | `remoteadmin_host_*_percent` | Prometheus |
| Тренд CPU / Тренд RAM / Load average (графики с историей) | `remoteadmin_host_*` | Prometheus |

## Установка

### 1. Плагин Infinity и data source JSON

1. Grafana → **Administration → Plugins and data → Plugins** → установите
   **Infinity** (`yesoreyeram-infinity-datasource`).
2. **Connections → Data sources → Add data source → Infinity**:
   - имя: `RemoteAdmin JSON`;
   - тип запроса: `JSON`;
   - URL базы: `http://127.0.0.1:8087` — адрес REST API RemoteAdmin
     (Настройки → REST API; если Grafana на другой машине, укажите IP хоста
     с RemoteAdmin и запустите API на этом адресе в настройках программы).

Проверка: в data source нажмите **Explore** и откройте
`http://127.0.0.1:8087/api/monitor` — должна вернуться таблица хостов.

### 2. (Рекомендуется) Prometheus для трендов

Базовый мониторинг с v1.18.0 работает без плагинов вообще — через `/metrics`:

```yaml
# /etc/prometheus/prometheus.yml — добавьте в scrape_configs:
scrape_configs:
  - job_name: remoteadmin
    scrape_interval: 15s
    static_configs:
      - targets: ["127.0.0.1:8087"]
```

После перезапуска Prometheus добавьте в Grafana data source **Prometheus**
(URL `http://127.0.0.1:9090`). Если Prometheus не используется — при импорте
просто выберите для панелей трендов датасорс Infinity или удалите эти панели.

### 3. Импорт дашборда

1. **Dashboards → New → Import** → загрузите файл
   [remoteadmin-infinity-dashboard.json](remoteadmin-infinity-dashboard.json).
2. Grafana спросит датасорсы: выберите `RemoteAdmin JSON` (Infinity) и ваш
   Prometheus.
3. Обновление — каждые 10 с; диапазон времени — последний час.

## Дальше можно

- алерты: `remoteadmin_host_disk_percent > 90` → письмо/telegram;
- переменная `$host` по `label_values(remoteadmin_host_up, ip)` — фильтр панелей;
- аннотации из аудита: Infinity-запрос на `/api/audit?n=50`.

API-эндпоинты и их поля описаны в [../api-examples.md](../api-examples.md).
