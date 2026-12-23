package main

// storage_app.go — связка приложения со слоем хранения internal/storage
// (Этап 8 ТЗ «Новый дизайн»: переход на SQLite).
//
// База storage.db живёт рядом с settings.json и принимает:
//   - журнал аудита (миграция из audit.jsonl при первом запуске);
//   - историю метрик CPU/RAM/Диск (для графиков за 24ч/7д);
//   - снимки инвентаризации железа и ПО (inventory.go).
//
// Отказоустойчивость: если база не открылась (диск, права), приложение
// продолжает работать как в v1.25.0 — журнал читается из audit.jsonl,
// метрики и снимки остаются в памяти. Настройки по-прежнему в лёгком
// settings.json.

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"remoteadmin/internal/storage"
)

// appDB — открытая база; nil, если SQLite недоступна.
var appDB *storage.DB

// dbFile — имя файла базы в каталоге конфигурации.
const dbFile = "storage.db"

// storageInit открывает базу и при первом запуске мигрирует audit.jsonl
// в таблицу audit_events. Вызывается после auditInit() (main.go).
func storageInit() {
	dir, err := configDir()
	if err != nil {
		return
	}
	db, err := storage.Open(filepath.Join(dir, dbFile))
	if err != nil {
		logf("warn", "SQLite недоступна (%v) — журнал, метрики и снимки остаются в файлах/памяти", err)
		return
	}
	appDB = db
	if n, _ := db.AuditCount(); n == 0 {
		if evs := readAuditJSONLFile(); len(evs) > 0 {
			if err := db.ImportAudit(toStorageAudit(evs)); err == nil {
				logf("info", "Журнал аудита мигрирован в SQLite: %d записей", len(evs))
			}
		}
	}
}

// storageClose закрывает базу при завершении работы.
func storageClose() {
	if appDB != nil {
		_ = appDB.Close()
		appDB = nil
	}
}

// ---------- конвертация типов ----------

func toStorageAudit(evs []AuditEntry) []storage.AuditEvent {
	out := make([]storage.AuditEvent, 0, len(evs))
	for _, e := range evs {
		out = append(out, storage.AuditEvent{
			Time: e.Time, User: e.User, Action: e.Action, Hosts: e.Hosts,
			Root: e.Root, Env: e.Env, OK: e.OK, Fail: e.Fail, Warn: e.Warn,
			Seconds: e.Seconds, Details: e.Details,
		})
	}
	return out
}

func fromStorageAudit(e storage.AuditEvent) AuditEntry {
	return AuditEntry{
		Time: e.Time, User: e.User, Action: e.Action, Hosts: e.Hosts,
		Root: e.Root, Env: e.Env, OK: e.OK, Fail: e.Fail, Warn: e.Warn,
		Seconds: e.Seconds, Details: e.Details,
	}
}

// readAuditJSONLFile читает записи из audit.jsonl (для разовой миграции).
func readAuditJSONLFile() []AuditEntry {
	p := auditPath()
	if p == "" {
		return nil
	}
	auditMu.Lock()
	defer auditMu.Unlock()
	f, err := os.Open(p)
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []AuditEntry
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var e AuditEntry
		if json.Unmarshal([]byte(line), &e) == nil {
			out = append(out, e)
		}
	}
	return out
}

// ---------- метрики ----------

// persistMetric пишет замер в базу (вызывается из applyStat в monitor.go;
// частота внутри storage ограничена — не чаще точки в минуту на хост).
func persistMetric(ip string, t time.Time, cpu, ram, disk float64) {
	if appDB != nil {
		appDB.AddMetric(ip, t, cpu, ram, disk)
	}
}

// metricHistoryBuckets — усреднённая история хоста для спарклайнов
// («Обзор» карточки: нагрузка за 24 часа).
func metricHistoryBuckets(ip string, since time.Time, n int) []storage.Bucket {
	if appDB == nil {
		return nil
	}
	return appDB.MetricBuckets(ip, since, n)
}

// ---------- снимки инвентаризации ----------

// invSnapshotKinds — два вида снимков: железо и установленное ПО.
const (
	invKindHardware = "hardware"
	invKindSoftware = "software"
)

// saveInvSnapshot сохраняет JSON-снимок в базу.
func saveInvSnapshot(ip, kind string, t time.Time, data []byte) error {
	if appDB == nil {
		return errNoStorage
	}
	return appDB.SaveSnapshot(ip, kind, t, data)
}

// loadInvSnapshot читает самый свежий снимок хоста.
func loadInvSnapshot(ip, kind string) ([]byte, time.Time, bool) {
	if appDB == nil {
		return nil, time.Time{}, false
	}
	data, ts, ok, err := appDB.LatestSnapshot(ip, kind)
	if err != nil || !ok {
		return nil, time.Time{}, false
	}
	return data, ts, true
}

// errNoStorage — маркер отсутствия базы (в лог, не пользователю).
var errNoStorage = errStorageUnavailable{}

type errStorageUnavailable struct{}

func (errStorageUnavailable) Error() string { return "SQLite недоступна" }
