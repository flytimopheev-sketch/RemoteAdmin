package main

// restapi_test.go — юнит-тесты REST API (v1.18.0): /metrics в формате
// Prometheus, кольцо журнала, конкурентный доступ к кэшу метрик
// (проверяется детектором гонок в CI: `go test -race`).

import (
        "net/http/httptest"
        "strconv"
        "strings"
        "sync"
        "testing"
        "time"
)

func TestMetricsTextBasic(t *testing.T) {
        // подготовка: два хоста, один «онлайн» с метриками, другой недоступен
        if err := store.AddHost("192.0.2.10", "Тест"); err != nil {
                t.Fatalf("AddHost: %v", err)
        }
        defer func() {
                store.RemoveHosts([]string{"192.0.2.10", "192.0.2.11"})
        }()
        if err := store.AddHost("192.0.2.11", "Тест"); err != nil {
                t.Fatalf("AddHost: %v", err)
        }
        monCacheSet("192.0.2.10", hostStat{CPUPct: 12.5, MemPct: 40, DiskPct: 66, Load1: 1.5, UpSec: 3600, Ts: time.Now()})
        monCacheSet("192.0.2.11", hostStat{Err: "dial: refused"})

        out := metricsText()
        for _, want := range []string{
                "# TYPE remoteadmin_build_info gauge",
                "remoteadmin_build_info{version=\"" + AppVersion + "\"",
                "remoteadmin_hosts_total " + strconv.Itoa(len(store.State.Hosts)),
                "remoteadmin_host_up{ip=\"192.0.2.10\",group=\"Тест\"} 1",
                "remoteadmin_host_up{ip=\"192.0.2.11\",group=\"Тест\"} 0",
                "remoteadmin_host_cpu_percent{ip=\"192.0.2.10\",group=\"Тест\"} 12.5",
                "remoteadmin_host_ram_percent{ip=\"192.0.2.10\",group=\"Тест\"} 40",
                "remoteadmin_host_disk_percent{ip=\"192.0.2.10\",group=\"Тест\"} 66",
                "remoteadmin_host_load1{ip=\"192.0.2.10\",group=\"Тест\"} 1.5",
                "remoteadmin_host_uptime_seconds{ip=\"192.0.2.10\",group=\"Тест\"} 3600",
                "group=\"Тест\"",
        } {
                if !strings.Contains(out, want) {
                        t.Errorf("в /metrics нет строки %q", want)
                }
        }
        // у недоступного хоста метрики нет
        if strings.Contains(out, "remoteadmin_host_cpu_percent{ip=\"192.0.2.11\"}") {
                t.Errorf("недоступный хост не должен отдавать метрики")
        }
}

func TestMetricsLabelEscaping(t *testing.T) {
        if got := metricsLabel("a\"b\\c\nd"); got != "a\\\"b\\\\c\\nd" {
                t.Fatalf("metricsLabel = %q", got)
        }
}

func TestJournalRing(t *testing.T) {
        for i := 0; i < 600; i++ {
                journalAppend("ok", "строка")
        }
        if got := journalTail(1000); len(got) != 500 {
                t.Fatalf("кольцо не ограничено: %d", len(got))
        }
        tail := journalTail(3)
        if len(tail) != 3 {
                t.Fatalf("tail(3) = %d", len(tail))
        }
        if tail[0].Text == "" || tail[0].Time == "" {
                t.Fatalf("пустые поля события: %+v", tail[0])
        }
}

func TestJournalAndMonCacheConcurrent(t *testing.T) {
        var wg sync.WaitGroup
        stop := make(chan struct{})
        for g := 0; g < 4; g++ {
                wg.Add(1)
                go func() {
                        defer wg.Done()
                        for {
                                select {
                                case <-stop:
                                        return
                                default:
                                }
                                journalAppend("cmd", "конкурентная запись")
                                monCacheSet("10.0.0.9", hostStat{CPUPct: 1})
                                _ = journalTail(10)
                                _ = monCacheGet()
                        }
                }()
        }
        time.Sleep(300 * time.Millisecond)
        close(stop)
        wg.Wait()
}

func TestAPIMetricsHandler(t *testing.T) {
        // Content-Type и код ответа через httptest без запуска TCP-сервера
        rec := httptest.NewRecorder()
        apiMetrics(rec, httptest.NewRequest("GET", "/metrics", nil))
        if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/plain") || !strings.Contains(ct, "version=0.0.4") {
                t.Fatalf("Content-Type = %q", ct)
        }
        if rec.Code != 200 {
                t.Fatalf("code = %d", rec.Code)
        }
        if !strings.Contains(rec.Body.String(), "remoteadmin_build_info") {
                t.Fatalf("body без метрик")
        }
}

func TestAPIStatusHandler(t *testing.T) {
        rec := httptest.NewRecorder()
        apiStatus(rec, httptest.NewRequest("GET", "/api/status", nil))
        if rec.Code != 200 {
                t.Fatalf("code = %d", rec.Code)
        }
        body := rec.Body.String()
        for _, want := range []string{"\"app\":", "\"version\": \"" + AppVersion + "\"", "\"mode\""} {
                if !strings.Contains(body, want) {
                        t.Fatalf("в /api/status нет %q: %s", want, body)
                }
        }
}
