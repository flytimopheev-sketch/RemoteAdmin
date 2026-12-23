package storage

import (
	"path/filepath"
	"testing"
	"time"
)

func openTest(t *testing.T) *DB {
	t.Helper()
	d, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

func TestAuditRoundtrip(t *testing.T) {
	d := openTest(t)
	e := AuditEvent{
		Time: "2026-12-22 10:00:00", User: "admin", Action: "Быстрая команда",
		Hosts: []string{"10.0.0.1", "10.0.0.2"}, Root: 1, Env: "prod",
		OK: 2, Warn: 1, Seconds: 3.5, Details: "df -h",
	}
	if err := d.AppendAudit(e); err != nil {
		t.Fatalf("AppendAudit: %v", err)
	}
	n, _ := d.AuditCount()
	if n != 1 {
		t.Fatalf("AuditCount = %d, хочу 1", n)
	}
	got, err := d.QueryAudit(0)
	if err != nil {
		t.Fatalf("QueryAudit: %v", err)
	}
	if len(got) != 1 || got[0].User != "admin" || len(got[0].Hosts) != 2 ||
		got[0].Root != 1 || got[0].Warn != 1 || got[0].Seconds != 3.5 ||
		got[0].Details != "df -h" {
		t.Fatalf("roundtrip не совпал: %+v", got[0])
	}
}

func TestAuditImportAndLimit(t *testing.T) {
	d := openTest(t)
	var batch []AuditEvent
	for i := 0; i < 150; i++ {
		batch = append(batch, AuditEvent{Time: "2026-01-01", User: "u", Action: "a"})
	}
	if err := d.ImportAudit(batch); err != nil {
		t.Fatalf("ImportAudit: %v", err)
	}
	n, _ := d.AuditCount()
	if n != 150 {
		t.Fatalf("после импорта %d записей, хочу 150", n)
	}
	head, _ := d.QueryAudit(10)
	if len(head) != 10 {
		t.Fatalf("LIMIT не сработал: %d", len(head))
	}
	d.ClearAudit()
	n, _ = d.AuditCount()
	if n != 0 {
		t.Fatalf("ClearAudit: осталось %d", n)
	}
}

func TestMetricsBuckets(t *testing.T) {
	d := openTest(t)
	now := time.Now()
	// 3 точки раз в минуту: две CPU=50, одна CPU=100.
	d.AddMetric("h1", now.Add(-3*time.Minute), 50, 10, 20)
	d.AddMetric("h1", now.Add(-2*time.Minute), 100, 10, 20)
	d.AddMetric("h1", now.Add(-1*time.Minute), 50, 10, 20)
	// вторая точка в ту же минуту на другом хосте — должна попасть в базу
	if !d.AddMetric("h2", now.Add(-1*time.Minute), 5, 5, 5) {
		t.Fatal("метрика другого хоста в ту же минуту должна писаться")
	}
	// throttling: точка в ту же минуту для h1 не пишется
	if d.AddMetric("h1", now.Add(-30*time.Second), 99, 99, 99) {
		t.Fatal("throttle не сработал: две метрики за одну минуту")
	}
	buckets := d.MetricBuckets("h1", now.Add(-10*time.Minute), 10)
	if len(buckets) != 10 {
		t.Fatalf("бакетов %d, хочу 10", len(buckets))
	}
	var cpuSum float64
	var nSum int
	for _, b := range buckets {
		cpuSum += b.CPU
		nSum += b.N
	}
	if nSum != 3 {
		t.Fatalf("точек в корзинах %d, хочу 3", nSum)
	}
	if cpuSum != 200 { // 50+100+50, каждая точка в своей минуте-корзине
		t.Fatalf("сумма CPU %v, хочу 200", cpuSum)
	}
	if empty := d.MetricBuckets("нет-такого-хоста", now.Add(-time.Hour), 4); empty != nil {
		t.Fatalf("для отсутствующего хоста ожидался nil, получено %v", empty)
	}
}

func TestSnapshotLifecycle(t *testing.T) {
	d := openTest(t)
	now := time.Now()
	// 12 снимков — в базе остаётся последние 10.
	for i := 0; i < 12; i++ {
		if err := d.SaveSnapshot("10.0.0.9", "hardware", now.Add(time.Duration(i)*time.Minute),
			[]byte("{\"i\":i"+string(rune('0'+i%10))+"}")); err != nil {
			t.Fatalf("SaveSnapshot: %v", err)
		}
	}
	n, _ := d.SnapshotCount("10.0.0.9", "hardware")
	if n != 10 {
		t.Fatalf("снимков %d, хочу 10 (prune)", n)
	}
	data, ts, ok, err := d.LatestSnapshot("10.0.0.9", "hardware")
	if err != nil || !ok {
		t.Fatalf("LatestSnapshot: ok=%v err=%v", ok, err)
	}
	if len(data) == 0 || ts.IsZero() {
		t.Fatal("пустой свежий снимок")
	}
	// другой kind — отдельная история
	if ok2, _ := d.SnapshotCount("10.0.0.9", "software"); ok2 != 0 {
		t.Fatal("software-снимки не должны пересекаться с hardware")
	}
	if _, _, ok3, _ := d.LatestSnapshot("нет-хоста", "hardware"); ok3 {
		t.Fatal("для отсутствующего хоста ok должен быть false")
	}
}
