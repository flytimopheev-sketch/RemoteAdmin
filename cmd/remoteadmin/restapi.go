package main

import (
        "encoding/base64"
        "encoding/json"
        "fmt"
        "net"
        "net/http"
        "strconv"
        "strings"
        "sync"
        "time"
)

// restapi.go — REST API и веб-дашборд (v1.16.0).
//
// Просьба пользователя: «включить функцию REST API, чтобы открывать через
// браузер мониторинг, журнал или еще что-нибудь через localhost».
//
//   GET /              — HTML-дашборд: таблица мониторинга + журнал (автообновление);
//   GET /api/status    — режим (gui/daemon), версия, время, число хостов;
//   GET /api/hosts     — список хостов (JSON);
//   GET /api/monitor   — последние метрики всех хостов (JSON, с меткой времени ts);
//   GET /api/journal   — последние события журнала (JSON);
//   GET /api/audit     — хвост аудита (JSON);
//   GET /metrics       — метрики в формате Prometheus (v1.18.0): Grafana,
//                        VictoriaMetrics, Zabbix и т.д. — без плагинов.
//
// Сервер стартует: (а) в GUI при включённой галке, (б) в демоне
// --scheduler-daemon — тогда мониторинг/журнал видны в браузере даже при
// закрытом окне программы. По умолчанию слушает только 127.0.0.1.

// ---------- общий кэш метрик ----------

var monMu sync.Mutex
var monCache = map[string]hostStat{} // ip -> последний замер

func monCacheSet(ip string, st hostStat) {
        monMu.Lock()
        monCache[ip] = st
        monMu.Unlock()
}

func monCacheGet() map[string]hostStat {
        monMu.Lock()
        defer monMu.Unlock()
        out := make(map[string]hostStat, len(monCache))
        for k, v := range monCache {
                out[k] = v
        }
        return out
}

// ---------- кольцо журнала (для REST) ----------

type journalEvent struct {
        Time string `json:"time"`
        Kind string `json:"kind"`
        Text string `json:"text"`
}

var journalMu sync.Mutex
var journalRing []journalEvent

func journalAppend(kind, text string) {
        journalMu.Lock()
        journalRing = append(journalRing, journalEvent{
                Time: time.Now().Format("2006-01-02 15:04:05"),
                Kind: kind, Text: text,
        })
        if len(journalRing) > 500 {
                journalRing = journalRing[len(journalRing)-500:]
        }
        journalMu.Unlock()
}

func journalTail(n int) []journalEvent {
        journalMu.Lock()
        defer journalMu.Unlock()
        if n > len(journalRing) {
                n = len(journalRing)
        }
        out := make([]journalEvent, n)
        copy(out, journalRing[len(journalRing)-n:])
        return out
}

// ---------- сервер ----------

var (
        apiServer *http.Server
        apiMu     sync.Mutex
        apiMode   = "gui" // gui | daemon
)

func apiAddr() string {
        s := store.State.Settings
        host := strings.TrimSpace(s.APIHost)
        if host == "" {
                host = "127.0.0.1"
        }
        port := s.APIPort
        if port <= 0 {
                port = 8087
        }
        return net.JoinHostPort(host, fmt.Sprintf("%d", port))
}

// startRestAPI запускает HTTP-сервер (если включён). Идемпотентно.
func startRestAPI() {
        apiMu.Lock()
        defer apiMu.Unlock()
        s := store.State.Settings
        if !s.APIEnabled {
                return
        }
        if apiServer != nil {
                return // уже работает
        }
        addr := apiAddr()
        mux := http.NewServeMux()
        mux.HandleFunc("/", apiIndex)
        mux.HandleFunc("/api/status", apiStatus)
        mux.HandleFunc("/api/hosts", apiHosts)
        mux.HandleFunc("/api/monitor", apiMonitor)
        mux.HandleFunc("/api/journal", apiJournal)
        mux.HandleFunc("/api/audit", apiAudit)
        mux.HandleFunc("/metrics", apiMetrics) // v1.18.0: Prometheus
        srv := &http.Server{Addr: addr, Handler: mux, ReadTimeout: 10 * time.Second, WriteTimeout: 20 * time.Second}
        apiServer = srv
        go func() {
                defer crashRecover("REST API")
                if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
                        logf("warn", "🌐 REST API: %v", err)
                        apiMu.Lock()
                        apiServer = nil
                        apiMu.Unlock()
                }
        }()
        logf("ok", "🌐 REST API запущен: http://%s/ (режим %s)", addr, apiMode)
}

// stopRestAPI останавливает сервер (если работает).
func stopRestAPI() {
        apiMu.Lock()
        defer apiMu.Unlock()
        if apiServer == nil {
                return
        }
        srv := apiServer
        apiServer = nil
        go func() {
                _ = srv.Close()
        }()
        logf("info", "🌐 REST API остановлен")
}

// restartRestAPI применяется после сохранения настроек.
func restartRestAPI() {
        if daemonMode {
                // в демоне настройки перечитываются на тике — просто перезапускаем
                stopRestAPI()
                startRestAPI()
                return
        }
        stopRestAPI()
        startRestAPI()
}

// ---------- обработчики ----------

func wJSON(w http.ResponseWriter, v interface{}) {
        w.Header().Set("Content-Type", "application/json; charset=utf-8")
        enc := json.NewEncoder(w)
        enc.SetIndent("", "  ")
        _ = enc.Encode(v)
}

func apiStatus(w http.ResponseWriter, _ *http.Request) {
        mode := "gui"
        if daemonMode {
                mode = "daemon"
        }
        wJSON(w, map[string]interface{}{
                "app":      AppName,
                "version":  AppVersion,
                "mode":     mode,
                "gui_open": !daemonMode,
                "hostname": osHostname(),
                "time":     time.Now().Format("2006-01-02 15:04:05"),
                "hosts":    len(store.State.Hosts),
                "gui_up":   true,
        })
}

func apiHosts(w http.ResponseWriter, _ *http.Request) {
        type hostJSON struct {
                IP    string `json:"ip"`
                Name  string `json:"name,omitempty"`
                Group string `json:"group,omitempty"`
                Env   string `json:"env,omitempty"`
        }
        var out []hostJSON
        for _, h := range store.State.Hosts {
                out = append(out, hostJSON{IP: h.IP, Name: h.Name, Group: h.Group, Env: h.Env})
        }
        if out == nil {
                out = []hostJSON{}
        }
        wJSON(w, out)
}

func apiMonitor(w http.ResponseWriter, _ *http.Request) {
        cache := monCacheGet()
        type monJSON struct {
                IP      string  `json:"ip"`
                Name    string  `json:"name,omitempty"`
                Online  bool    `json:"online"`
                CPU     float64 `json:"cpu_pct"`
                RAM     float64 `json:"ram_pct"`
                Disk    float64 `json:"disk_pct"`
                Load    float64 `json:"load1"`
                Kernel  string  `json:"kernel,omitempty"`
                Uptime  string  `json:"uptime,omitempty"`
                Updates string  `json:"updates,omitempty"`
                Ts      int64   `json:"ts,omitempty"` // v1.18.0: момент замера (unix) — временные ряды в Grafana/Infinity
                Error   string  `json:"error,omitempty"`
        }
        var out []monJSON
        for _, h := range store.State.Hosts {
                st, ok := cache[h.IP]
                m := monJSON{IP: h.IP, Name: h.Name}
                if !ok {
                        out = append(out, m)
                        continue
                }
                m.Online = st.Err == ""
                m.CPU, m.RAM, m.Disk, m.Load = st.CPUPct, st.MemPct, st.DiskPct, st.Load1
                m.Kernel, m.Error = st.Kernel, st.Err
                m.Uptime = humanUptime(st.UpSec)
                if !st.Ts.IsZero() {
                        m.Ts = st.Ts.Unix()
                }
                if daemonMode {
                        m.Updates = "—"
                } else {
                        m.Updates = updatesText(h.IP)
                }
                out = append(out, m)
        }
        if out == nil {
                out = []monJSON{}
        }
        wJSON(w, out)
}

func apiJournal(w http.ResponseWriter, r *http.Request) {
        n := atoiSafe(r.URL.Query().Get("n"))
        if n <= 0 || n > 500 {
                n = 100
        }
        out := journalTail(n)
        if out == nil {
                out = []journalEvent{}
        }
        wJSON(w, out)
}

func apiAudit(w http.ResponseWriter, r *http.Request) {
        n := atoiSafe(r.URL.Query().Get("n"))
        if n <= 0 || n > 500 {
                n = 100
        }
        all := auditReadAll()
        if len(all) > n {
                all = all[len(all)-n:]
        }
        if all == nil {
                all = []AuditEntry{}
        }
        wJSON(w, all)
}

// ---------- Prometheus /metrics (v1.18.0) ----------

// metricsLabel — безопасное значение метки (кавычки/переводы строк не допускаются).
func metricsLabel(v string) string {
        if v == "" {
                return v
        }
        r := strings.NewReplacer("\\", "\\\\", "\"", "\\\"", "\n", "\\n", "\r", "\\r")
        return r.Replace(v)
}

func metricsLine(name, labels string, val float64) string {
        if labels != "" {
                return fmt.Sprintf("%s{%s} %s\n", name, labels, strconv.FormatFloat(val, 'g', -1, 64))
        }
        return fmt.Sprintf("%s %s\n", name, strconv.FormatFloat(val, 'g', -1, 64))
}

// metricsText — экспозиция в текстовом формате Prometheus (version=0.0.4).
// Зависимости не нужны: набор метрик прост и стабилен.
// Метрики: build-инфо, число хостов, up/онлайн, CPU/RAM/диск/load/uptime по хостам.
func metricsText() string {
        var b strings.Builder
        mode := "gui"
        if daemonMode {
                mode = "daemon"
        }
        b.WriteString("# HELP remoteadmin_build_info Build information of RemoteAdmin.\n# TYPE remoteadmin_build_info gauge\n")
        b.WriteString(fmt.Sprintf("remoteadmin_build_info{version=\"%s\",mode=\"%s\"} 1\n", AppVersion, mode))

        cache := monCacheGet()
        online := 0
        b.WriteString("# HELP remoteadmin_hosts_total Number of configured hosts.\n# TYPE remoteadmin_hosts_total gauge\n")
        b.WriteString(fmt.Sprintf("remoteadmin_hosts_total %d\n", len(store.State.Hosts)))

        b.WriteString("# HELP remoteadmin_host_up 1 if the last monitoring sample succeeded.\n# TYPE remoteadmin_host_up gauge\n")
        b.WriteString("# HELP remoteadmin_host_cpu_percent CPU usage percent.\n# TYPE remoteadmin_host_cpu_percent gauge\n")
        b.WriteString("# HELP remoteadmin_host_ram_percent RAM usage percent.\n# TYPE remoteadmin_host_ram_percent gauge\n")
        b.WriteString("# HELP remoteadmin_host_disk_percent Root/disk usage percent (largest df value).\n# TYPE remoteadmin_host_disk_percent gauge\n")
        b.WriteString("# HELP remoteadmin_host_load1 Load average for 1 minute.\n# TYPE remoteadmin_host_load1 gauge\n")
        b.WriteString("# HELP remoteadmin_host_uptime_seconds Host uptime in seconds.\n# TYPE remoteadmin_host_uptime_seconds gauge\n")
        b.WriteString("# HELP remoteadmin_monitor_sample_timestamp_seconds Unix time of the last monitoring sample.\n# TYPE remoteadmin_monitor_sample_timestamp_seconds gauge\n")

        for _, h := range store.State.Hosts {
                lbl := fmt.Sprintf("ip=\"%s\"", metricsLabel(h.IP))
                if h.Name != "" {
                        lbl += fmt.Sprintf(",name=\"%s\"", metricsLabel(h.Name))
                }
                if h.Group != "" {
                        lbl += fmt.Sprintf(",group=\"%s\"", metricsLabel(h.Group))
                }
                if h.Env != "" {
                        lbl += fmt.Sprintf(",env=\"%s\"", metricsLabel(h.Env))
                }
                st, ok := cache[h.IP]
                if !ok {
                        b.WriteString(metricsLine("remoteadmin_host_up", lbl, 0))
                        continue
                }
                if st.Err == "" {
                        online++
                        b.WriteString(metricsLine("remoteadmin_host_up", lbl, 1))
                        b.WriteString(metricsLine("remoteadmin_host_cpu_percent", lbl, st.CPUPct))
                        b.WriteString(metricsLine("remoteadmin_host_ram_percent", lbl, st.MemPct))
                        b.WriteString(metricsLine("remoteadmin_host_disk_percent", lbl, st.DiskPct))
                        b.WriteString(metricsLine("remoteadmin_host_load1", lbl, st.Load1))
                        if st.UpSec > 0 {
                                b.WriteString(metricsLine("remoteadmin_host_uptime_seconds", lbl, float64(st.UpSec)))
                        }
                        if !st.Ts.IsZero() {
                                b.WriteString(metricsLine("remoteadmin_monitor_sample_timestamp_seconds", lbl, float64(st.Ts.Unix())))
                        }
                } else {
                        b.WriteString(metricsLine("remoteadmin_host_up", lbl, 0))
                }
        }
        b.WriteString("# HELP remoteadmin_hosts_online Number of hosts that responded at the last sample.\n# TYPE remoteadmin_hosts_online gauge\n")
        b.WriteString(fmt.Sprintf("remoteadmin_hosts_online %d\n", online))
        return b.String()
}

// apiMetrics отдаёт метрики для Prometheus-совместимых систем.
func apiMetrics(w http.ResponseWriter, _ *http.Request) {
        w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
        _, _ = w.Write([]byte(metricsText()))
}

// ---------- HTML-дашборд ----------

func apiIndex(w http.ResponseWriter, _ *http.Request) {
        w.Header().Set("Content-Type", "text/html; charset=utf-8")
        _, _ = w.Write([]byte(dashboardHTML()))
}

func dashboardHTML() string {
        mode := "GUI"
        if daemonMode {
                mode = "фоновый демон"
        }
        logo := ""
        if b := emailLogo(); len(b) > 0 {
                logo = "<img src=\"data:image/png;base64," + base64.StdEncoding.EncodeToString(b) + "\" width=\"34\" height=\"34\" style=\"border-radius:8px;vertical-align:middle\"> "
        }
        var rows strings.Builder
        cache := monCacheGet()
        for _, h := range store.State.Hosts {
                st, ok := cache[h.IP]
                name := h.DisplayName()
                if !ok {
                        rows.WriteString(fmt.Sprintf("<tr><td>%s</td><td>%s</td><td colspan=\"7\" style=\"color:#7a8399\">нет данных (мониторинг включите в программе)</td></tr>", name, h.IP))
                        continue
                }
                if st.Err != "" {
                        rows.WriteString(fmt.Sprintf("<tr><td>%s</td><td>%s</td><td colspan=\"7\" style=\"color:#f87171\">ошибка: %s</td></tr>", name, h.IP, htmlEscapeDash(st.Err)))
                        continue
                }
                bar := func(pct float64) string {
                        col := "#34d399"
                        switch {
                        case pct >= 90:
                                col = "#f87171"
                        case pct >= 70:
                                col = "#fbbf24"
                        }
                        return fmt.Sprintf("<div style=\"background:#2a3145;border-radius:5px;width:120px;height:12px\"><div style=\"background:%s;border-radius:5px;width:%.0f%%;height:12px\"></div></div> %.0f%%", col, pct, pct)
                }
                upd := "—"
                if !daemonMode {
                        upd = updatesText(h.IP)
                }
                rows.WriteString(fmt.Sprintf(
                        "<tr><td><b>%s</b></td><td>%s</td><td>%s</td><td>%s</td><td>%s</td><td>%.2f</td><td>%s</td><td>%s</td><td>%s</td></tr>",
                        name, h.IP, bar(st.CPUPct), bar(st.MemPct), bar(st.DiskPct), st.Load1,
                        htmlEscapeDash(st.Kernel), htmlEscapeDash(humanUptime(st.UpSec)), htmlEscapeDash(upd)))
        }
        if rows.Len() == 0 {
                rows.WriteString("<tr><td colspan=\"9\" style=\"color:#7a8399\">Хосты не добавлены</td></tr>")
        }
        var jr strings.Builder
        for _, e := range journalTail(40) {
                col := "#a8b3c9"
                switch e.Kind {
                case "ok":
                        col = "#34d399"
                case "fail", "err":
                        col = "#f87171"
                case "warn":
                        col = "#fbbf24"
                case "cmd":
                        col = "#7dd3fc"
                case "accent":
                        col = "#7c8cff"
                }
                fmt.Fprintf(&jr, "<div style=\"margin:2px 0\"><span style=\"color:#5a6478\">%s</span> <span style=\"color:%s\">%s</span></div>", e.Time, col, htmlEscapeDash(e.Text))
        }
        return fmt.Sprintf(`<!doctype html>
<html lang="ru"><head><meta charset="utf-8">
<meta http-equiv="refresh" content="20">
<title>RemoteAdmin — мониторинг</title>
<style>
body{font-family:'Segoe UI',Arial,sans-serif;background:#1e2433;color:#dfe4ee;margin:0;padding:20px}
.card{background:#262e42;border-radius:12px;padding:16px 20px;margin-bottom:14px;max-width:1100px}
h1{font-size:20px;margin:0} h2{font-size:15px;color:#a8b3c9;margin:0 0 10px 0}
table{border-collapse:collapse;width:100%%;font-size:13px}
td,th{padding:6px 10px;border-bottom:1px solid #333c55;text-align:left}
th{color:#a8b3c9;font-weight:600}
.muted{color:#7a8399;font-size:12px}
</style></head><body>
<div class="card"><table><tr><td style="border:none">%s<h1>RemoteAdmin %s</h1></td>
<td style="border:none;text-align:right" class="muted">режим: %s · хост: %s · %s<br>обновление страницы — каждые 20 с</td></tr></table></div>
<div class="card"><h2>Мониторинг хостов</h2>
<table><tr><th>Хост</th><th>IP</th><th>CPU</th><th>RAM</th><th>Диск</th><th>Load</th><th>Ядро</th><th>Работает</th><th>Обновления</th></tr>
%s</table>
<div class="muted" style="margin-top:8px">Если программа закрыта и демон не запущен — страница не откроется: так видно, что RemoteAdmin выключен. Запустите в фоне: <code>remoteadmin --scheduler-daemon</code> — мониторинг и журнал останутся доступны здесь.</div>
</div>
<div class="card"><h2>Журнал (последние события)</h2>%s</div>
<div class="card muted">JSON: <a style="color:#7dd3fc" href="/api/status">/api/status</a> · <a style="color:#7dd3fc" href="/api/hosts">/api/hosts</a> · <a style="color:#7dd3fc" href="/api/monitor">/api/monitor</a> · <a style="color:#7dd3fc" href="/api/journal">/api/journal</a> · <a style="color:#7dd3fc" href="/api/audit">/api/audit</a> · <a style="color:#7dd3fc" href="/metrics">/metrics</a> (Prometheus)</div>
</body></html>`, logo, AppVersion, mode, osHostname(), time.Now().Format("02.01 15:04:05"), rows.String(), jr.String())
}

func htmlEscapeDash(s string) string {
        if strings.TrimSpace(s) == "" {
                return "—"
        }
        r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
        return r.Replace(s)
}

// ---------- фоновый сборщик метрик (демон) ----------

var daemonAlerted = map[string]bool{}

// runDaemonMonitor — цикл опроса хостов без GUI: раз в 30 с собирает метрики
// в общий кэш (их отдаёт REST API) и отправляет почтовые алерты по диску.
func runDaemonMonitor() {
        for {
                func() {
                        defer crashRecover("демон: мониторинг")
                        s := store.State.Settings
                        if s.APIEnabled || s.EmailOnDisk {
                                var sem = make(chan struct{}, 8)
                                var wg sync.WaitGroup
                                for _, h := range store.State.Hosts {
                                        wg.Add(1)
                                        go func(ip string) {
                                                defer crashRecover("демон: хост")
                                                defer wg.Done()
                                                sem <- struct{}{}
                                                defer func() { <-sem }()
                                                st := collectStatFor(ip)
                                                monCacheSet(ip, st)
                                                // алерт «диск переполняется» — как в GUI
                                                if st.Err == "" && s.EmailOnDisk {
                                                        thr := s.EmailDiskThr
                                                        if thr <= 0 {
                                                                thr = 90
                                                        }
                                                        if st.DiskPct >= float64(thr) && !daemonAlerted["disk:"+ip] {
                                                                daemonAlerted["disk:"+ip] = true
                                                                goSafe("демон: алерт", func() { sendMonitorAlert(ip, "disk", st.DiskPct, thr) })
                                                        }
                                                }
                                        }(h.IP)
                                }
                                wg.Wait()
                        }
                }()
                time.Sleep(30 * time.Second)
        }
}
