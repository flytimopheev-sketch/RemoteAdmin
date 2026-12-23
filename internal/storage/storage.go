// Package storage — слой хранения RemoteAdmin (Этап 8 ТЗ «Новый дизайн»).
//
// SQLite-база (github.com/mattn/go-sqlite3: amalgamation компилируется в
// бинарник через CGO, внешние библиотеки не нужны) располагается рядом
// с settings.json и принимает на себя то, что раньше росло в файлах и
// мешало масштабированию:
//
//	audit_events   — журнал аудита (переехал из audit.jsonl);
//	metrics        — история замеров CPU/RAM/Диск (для графиков 24ч/7д);
//	inv_snapshots  — снимки инвентаризации железа и ПО.
//
// Настройки интерфейса по-прежнему живут в лёгком settings.json — пакет
// осознанно не знает ничего о GTK и структурах приложения: полезные
// нагрузки снимков хранятся как непрозрачный JSON, типы событий зеркалят
// файловые структуры main-пакета. Это первый шаг разбиения монолита на
// internal/ пакеты (domain/storage/ssh/inventory/ui).
package storage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	// Драйвер SQLite: amalgamation sqlite3.c компилируется в бинарник,
	// отдельная libsqlite3 на хосте не нужна (важно для AppImage и РЕД ОС).
	_ "github.com/mattn/go-sqlite3"
)

// AuditEvent — одна запись журнала аудита («кто, когда, что и на каких
// хостах запускал»). Поля повторяют файловый формат audit.jsonl.
type AuditEvent struct {
	Time    string   `json:"time"`            // 2026-11-13 10:24:31
	User    string   `json:"user"`            // локальный пользователь ОС
	Action  string   `json:"action"`          // «Быстрая команда», «Плейбук: имя»…
	Hosts   []string `json:"hosts,omitempty"` // затронутые хосты
	Root    int      `json:"root,omitempty"`  // задач с повышенными правами
	Env     string   `json:"env,omitempty"`   // среды выбранных хостов
	OK      int      `json:"ok"`
	Fail    int      `json:"fail"`
	Warn    int      `json:"warn,omitempty"`
	Seconds float64  `json:"seconds,omitempty"` // длительность выполнения
	Details string   `json:"details,omitempty"` // короткая деталь (команда/файл)
}

// MetricPoint — один замер нагрузки хоста (доли 0..1 либо проценты 0..100 —
// на усмотрение вызывающей стороны).
type MetricPoint struct {
	Host string
	T    time.Time
	CPU  float64
	RAM  float64
	Disk float64
}

// Bucket — усреднённый срез истории метрик; элемент графика за период.
type Bucket struct {
	N              int
	CPU, RAM, Disk float64
}

const (
	// keepSnapshotsPerHost — сколько последних снимков каждого вида
	// хранится на хост (старые удаляются при сохранении нового).
	keepSnapshotsPerHost = 10
	// keepMetricsDays — глубина истории метрик, дней (чистится при открытии).
	keepMetricsDays = 30
	// metricMinInterval — минимальный интервал записи метрики в базу,
	// секунд: при опросе раз в 5 с в базу попадает точка раз в минуту —
	// для графиков за 24ч/7д этого достаточно, а таблица растёт в 12 раз
	// медленнее.
	metricMinInterval = 60
)

// DB — потокобезопасная оболочка над SQLite-базой.
type DB struct {
	mu       sync.Mutex
	sq       *sql.DB
	lastHost map[string]time.Time // host -> время последней записанной метрики
}

// Open открывает (при необходимости — создаёт) базу по пути path.
// Одна DB на процесс; повторный вызов Open не требуется.
func Open(path string) (*DB, error) {
	if path == "" {
		return nil, errors.New("storage: пустой путь к базе")
	}
	sq, err := sql.Open("sqlite3", path)
	if err != nil {
		return nil, fmt.Errorf("storage: открыть базу: %w", err)
	}
	// WAL — параллельные чтения журнала не блокируют запись метрик.
	for _, pragma := range []string{
		"PRAGMA journal_mode=WAL",
		"PRAGMA synchronous=NORMAL",
		"PRAGMA busy_timeout=5000",
	} {
		if _, err := sq.Exec(pragma); err != nil {
			sq.Close()
			return nil, fmt.Errorf("storage: %s: %w", pragma, err)
		}
	}
	if err := createSchema(sq); err != nil {
		sq.Close()
		return nil, err
	}
	d := &DB{sq: sq, lastHost: map[string]time.Time{}}
	d.pruneOldMetrics(time.Now().AddDate(0, 0, -keepMetricsDays))
	return d, nil
}

// Close закрывает базу.
func (d *DB) Close() error {
	if d == nil || d.sq == nil {
		return nil
	}
	return d.sq.Close()
}

func createSchema(sq *sql.DB) error {
	_, err := sq.Exec(`
CREATE TABLE IF NOT EXISTS audit_events (
	id      INTEGER PRIMARY KEY AUTOINCREMENT,
	ts      TEXT NOT NULL DEFAULT '',
	user    TEXT NOT NULL DEFAULT '',
	action  TEXT NOT NULL DEFAULT '',
	hosts   TEXT NOT NULL DEFAULT '',
	root    INTEGER NOT NULL DEFAULT 0,
	env     TEXT NOT NULL DEFAULT '',
	ok      INTEGER NOT NULL DEFAULT 0,
	fail    INTEGER NOT NULL DEFAULT 0,
	warn    INTEGER NOT NULL DEFAULT 0,
	seconds REAL NOT NULL DEFAULT 0,
	details TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_audit_ts ON audit_events(ts);
CREATE TABLE IF NOT EXISTS metrics (
	id   INTEGER PRIMARY KEY AUTOINCREMENT,
	host TEXT NOT NULL,
	ts   REAL NOT NULL,
	cpu  REAL NOT NULL DEFAULT -1,
	ram  REAL NOT NULL DEFAULT -1,
	disk REAL NOT NULL DEFAULT -1
);
CREATE INDEX IF NOT EXISTS idx_metrics_host_ts ON metrics(host, ts);
CREATE TABLE IF NOT EXISTS inv_snapshots (
	id   INTEGER PRIMARY KEY AUTOINCREMENT,
	host TEXT NOT NULL,
	kind TEXT NOT NULL,
	ts   REAL NOT NULL,
	data TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_inv_host_kind ON inv_snapshots(host, kind);
`)
	if err != nil {
		return fmt.Errorf("storage: схема: %w", err)
	}
	return nil
}

// ---------- аудит ----------

// AppendAudit добавляет запись журнала аудита.
func (d *DB) AppendAudit(e AuditEvent) error {
	if d == nil || d.sq == nil {
		return errors.New("storage: база не открыта")
	}
	hosts, _ := json.Marshal(e.Hosts)
	d.mu.Lock()
	defer d.mu.Unlock()
	_, err := d.sq.Exec(`INSERT INTO audit_events
		(ts, user, action, hosts, root, env, ok, fail, warn, seconds, details)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
		e.Time, e.User, e.Action, string(hosts), e.Root, e.Env,
		e.OK, e.Fail, e.Warn, e.Seconds, e.Details)
	if err != nil {
		return fmt.Errorf("storage: аудиту записать: %w", err)
	}
	return nil
}

// ImportAudit bulk-загружает записи (миграция audit.jsonl → таблица).
func (d *DB) ImportAudit(events []AuditEvent) error {
	if d == nil || d.sq == nil {
		return errors.New("storage: база не открыта")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	tx, err := d.sq.Begin()
	if err != nil {
		return err
	}
	stmt, err := tx.Prepare(`INSERT INTO audit_events
		(ts, user, action, hosts, root, env, ok, fail, warn, seconds, details)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		tx.Rollback()
		return err
	}
	defer stmt.Close()
	for _, e := range events {
		hosts, _ := json.Marshal(e.Hosts)
		if _, err := stmt.Exec(e.Time, e.User, e.Action, string(hosts),
			e.Root, e.Env, e.OK, e.Fail, e.Warn, e.Seconds, e.Details); err != nil {
			tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

// QueryAudit возвращает записи аудита (новые снизу, как в файле);
// limit <= 0 — все.
func (d *DB) QueryAudit(limit int) ([]AuditEvent, error) {
	if d == nil || d.sq == nil {
		return nil, errors.New("storage: база не открыта")
	}
	q := `SELECT ts, user, action, hosts, root, env, ok, fail, warn, seconds, details
	      FROM audit_events ORDER BY id`
	if limit > 0 {
		q += fmt.Sprintf(" LIMIT %d", limit)
	}
	d.mu.Lock()
	rows, err := d.sq.Query(q)
	d.mu.Unlock()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AuditEvent
	for rows.Next() {
		var e AuditEvent
		var hosts string
		if err := rows.Scan(&e.Time, &e.User, &e.Action, &hosts, &e.Root,
			&e.Env, &e.OK, &e.Fail, &e.Warn, &e.Seconds, &e.Details); err != nil {
			return nil, err
		}
		if hosts != "" {
			_ = json.Unmarshal([]byte(hosts), &e.Hosts)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// AuditCount — число записей в журнале.
func (d *DB) AuditCount() (int64, error) {
	if d == nil || d.sq == nil {
		return 0, errors.New("storage: база не открыта")
	}
	var n int64
	err := d.sq.QueryRow(`SELECT COUNT(*) FROM audit_events`).Scan(&n)
	return n, err
}

// ClearAudit полностью очищает журнал (кнопка «Удалить весь журнал»).
func (d *DB) ClearAudit() error {
	if d == nil || d.sq == nil {
		return errors.New("storage: база не открыта")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	_, err := d.sq.Exec(`DELETE FROM audit_events`)
	return err
}

// ---------- метрики ----------

// AddMetric записывает замер нагрузки. Частота ограничена:
// не чаще одного раза в metricMinInterval на хост (лишние точки — шум для
// графиков и лишний объём базы). Возвращает true, если точка записана.
func (d *DB) AddMetric(host string, t time.Time, cpu, ram, disk float64) bool {
	if d == nil || d.sq == nil || host == "" {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if last, seen := d.lastHost[host]; seen && t.Sub(last) < metricMinInterval*time.Second {
		return false
	}
	if _, err := d.sq.Exec(`INSERT INTO metrics (host, ts, cpu, ram, disk)
		VALUES (?,?,?,?,?)`, host, float64(t.Unix()), cpu, ram, disk); err != nil {
		return false
	}
	if len(d.lastHost) > 4096 {
		d.lastHost = map[string]time.Time{host: t}
	} else {
		d.lastHost[host] = t
	}
	return true
}

// MetricBuckets возвращает усреднённую историю хоста с момента since,
// разбитую на n корзин (для отрисовки спарклайна без перегрузки Cairo).
// «Нет данных» ошибкой не считается — возвращается пустой список.
func (d *DB) MetricBuckets(host string, since time.Time, n int) []Bucket {
	if d == nil || d.sq == nil || host == "" || n <= 0 {
		return nil
	}
	d.mu.Lock()
	rows, err := d.sq.Query(`SELECT ts, cpu, ram, disk FROM metrics
		WHERE host = ? AND ts >= ? ORDER BY ts`, host, float64(since.Unix()))
	d.mu.Unlock()
	if err != nil {
		return nil
	}
	defer rows.Close()
	type pt struct {
		ts, cpu, ram, disk float64
	}
	var pts []pt
	for rows.Next() {
		var p pt
		if rows.Scan(&p.ts, &p.cpu, &p.ram, &p.disk) == nil {
			pts = append(pts, p)
		}
	}
	if len(pts) == 0 {
		return nil
	}
	end := time.Now().Unix()
	start := since.Unix()
	span := float64(end - start)
	if span <= 0 {
		span = 1
	}
	out := make([]Bucket, n)
	for _, p := range pts {
		idx := int((p.ts - float64(start)) / span * float64(n))
		if idx >= n {
			idx = n - 1
		}
		if idx < 0 {
			idx = 0
		}
		b := &out[idx]
		b.N++
		b.CPU += p.cpu
		b.RAM += p.ram
		b.Disk += p.disk
	}
	for i := range out {
		if out[i].N > 0 {
			out[i].CPU /= float64(out[i].N)
			out[i].RAM /= float64(out[i].N)
			out[i].Disk /= float64(out[i].N)
		}
	}
	return out
}

// pruneOldMetrics удаляет метрики старше cutoff (вызывается при открытии).
func (d *DB) pruneOldMetrics(cutoff time.Time) {
	if d == nil || d.sq == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	_, _ = d.sq.Exec(`DELETE FROM metrics WHERE ts < ?`, float64(cutoff.Unix()))
}

// ---------- снимки инвентаризации ----------

// SaveSnapshot сохраняет снимок (data — непрозрачный JSON приложения) и
// подрезает историю до keepSnapshotsPerHost последних снимков вида kind.
func (d *DB) SaveSnapshot(host, kind string, t time.Time, data []byte) error {
	if d == nil || d.sq == nil || host == "" || kind == "" {
		return errors.New("storage: снимок: пустые параметры")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, err := d.sq.Exec(`INSERT INTO inv_snapshots (host, kind, ts, data)
		VALUES (?,?,?,?)`, host, kind, float64(t.Unix()), string(data)); err != nil {
		return err
	}
	_, _ = d.sq.Exec(`DELETE FROM inv_snapshots WHERE host = ? AND kind = ? AND id NOT IN
		(SELECT id FROM inv_snapshots WHERE host = ? AND kind = ?
		 ORDER BY id DESC LIMIT ?)`, host, kind, host, kind, keepSnapshotsPerHost)
	return nil
}

// LatestSnapshot возвращает самый свежий снимок хоста данного вида.
func (d *DB) LatestSnapshot(host, kind string) ([]byte, time.Time, bool, error) {
	if d == nil || d.sq == nil {
		return nil, time.Time{}, false, errors.New("storage: база не открыта")
	}
	d.mu.Lock()
	row := d.sq.QueryRow(`SELECT ts, data FROM inv_snapshots
		WHERE host = ? AND kind = ? ORDER BY id DESC LIMIT 1`, host, kind)
	d.mu.Unlock()
	var ts float64
	var data string
	err := row.Scan(&ts, &data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, time.Time{}, false, nil
	}
	if err != nil {
		return nil, time.Time{}, false, err
	}
	return []byte(data), time.Unix(int64(ts), 0), true, nil
}

// SnapshotCount — сколько снимков вида kind накоплено для хоста.
func (d *DB) SnapshotCount(host, kind string) (int, error) {
	if d == nil || d.sq == nil {
		return 0, errors.New("storage: база не открыта")
	}
	var n int
	err := d.sq.QueryRow(`SELECT COUNT(*) FROM inv_snapshots
		WHERE host = ? AND kind = ?`, host, kind).Scan(&n)
	return n, err
}
