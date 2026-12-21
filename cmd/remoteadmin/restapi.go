package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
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
	// v1.20.0: все обработчики за middleware (Host-проверка + токен при
	// внешней привязке) — раньше API без аутентификации был доступен
	// всей сети при APIHost=0.0.0.0: инвентарь, журнал, аудит
	mux.HandleFunc("/", apiAuth(apiIndex))
	mux.HandleFunc("/api/status", apiAuth(apiStatus))
	mux.HandleFunc("/api/hosts", apiAuth(apiHosts))
	mux.HandleFunc("/api/monitor", apiAuth(apiMonitor))
	mux.HandleFunc("/api/journal", apiAuth(apiJournal))
	mux.HandleFunc("/api/audit", apiAuth(apiAudit))
	mux.HandleFunc("/metrics", apiAuth(apiMetrics)) // v1.18.0: Prometheus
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
	// обе ветки (демон/GUI) делали одно и то же — одна реализация
	stopRestAPI()
	startRestAPI()
}

// ---------- аутентификация API (v1.20.0) ----------

var apiAuthWarnOnce sync.Once

// apiLoopbackBind — привязан ли сервер ТОЛЬКО к локальному интерфейсу.
func apiLoopbackBind() bool {
	host := strings.TrimSpace(store.State.Settings.APIHost)
	if host == "" {
		host = "127.0.0.1"
	}
	switch strings.Trim(host, "[]") {
	case "127.0.0.1", "localhost", "::1":
		return true
	}
	return false
}

// expectedAPIToken — токен доступа из настроек или окружения.
func expectedAPIToken() string {
	if t := strings.TrimSpace(os.Getenv("RA_API_TOKEN")); t != "" {
		return t
	}
	return strings.TrimSpace(store.State.Settings.APIToken)
}

// hostHeaderAllowed — защита от DNS-rebinding: при подмене DNS браузер
// отправляет Host: домен-атакующего; нормальное использование — IP или
// localhost. Незнакомые имена отклоняются.
func hostHeaderAllowed(h string) bool {
	h = strings.TrimSpace(h)
	if h == "" {
		return false
	}
	host := h
	if hp, _, err := net.SplitHostPort(h); err == nil {
		host = hp
	}
	host = strings.ToLower(strings.Trim(host, "[]"))
	if host == "localhost" {
		return true
	}
	if net.ParseIP(host) != nil {
		return true
	}
	if bind := strings.ToLower(strings.TrimSpace(store.State.Settings.APIHost)); bind != "" && host == strings.Trim(bind, "[]") {
		return true
	}
	return false
}

// apiAuth — общий middleware REST API.
func apiAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !hostHeaderAllowed(r.Host) {
			http.Error(w, "Forbidden: неожиданный заголовок Host", http.StatusForbidden)
			return
		}
		if !apiLoopbackBind() {
			tok := expectedAPIToken()
			if tok == "" {
				apiAuthWarnOnce.Do(func() {
					logf("fail", "🌐 REST API привязан к внешнему адресу без токена — запросы отклоняются. Задайте токен в Настройки → REST API или переменной RA_API_TOKEN")
				})
				http.Error(w, "Unauthorized: REST API при внешней привязке требует токен (Настройки → REST API → Токен, либо переменная RA_API_TOKEN)", http.StatusUnauthorized)
				return
			}
			got := r.Header.Get("X-API-Token")
			if got == "" {
				if ah := r.Header.Get("Authorization"); strings.HasPrefix(ah, "Bearer ") {
					got = strings.TrimPrefix(ah, "Bearer ")
				}
			}
			if got == "" {
				got = r.URL.Query().Get("token")
			}
			if got != tok {
				http.Error(w, "Unauthorized: неверный токен", http.StatusUnauthorized)
				return
			}
		}
		next(w, r)
	}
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

// dashTheme — одна тема localhost-дашборда (v1.24.0). Все цвета вынесены
// в CSS-переменные, поэтому темы меняются без дублирования правил.
type dashTheme struct {
	id    string
	title string
}

var dashThemes = []dashTheme{
	{"midnight", "Полночь — тёмно-синяя, индиго-акценты (по умолчанию)"},
	{"ocean", "Океан — глубокая бирюза, аквамариновые акценты"},
	{"forest", "Лес — тёмно-зелёная, изумрудные акценты"},
	{"plum", "Слива — тёмно-фиолетовая, лавандовые акценты"},
	{"graphite", "Графит — нейтральная тёмно-серая, стальные акценты"},
	{"light", "Светлая — белые карточки для ярко освещённых помещений"},
}

// dashThemeID — текущая тема дашборда (Настройки → REST API и localhost).
// Неизвестное/пустое значение (старый state.json) = «Полночь».
func dashThemeID() string {
	id := strings.TrimSpace(store.State.Settings.DashTheme)
	for _, t := range dashThemes {
		if t.id == id {
			return id
		}
	}
	return "midnight"
}

// dashThemeVars — блок CSS-переменных выбранной темы. Переменные:
// фон (--bg), карточки (--card/--card2), линии (--line), текст (--text/--muted),
// акцент (--accent + свечения --glow/--hover), полосы загрузки (--barbg),
// код (--codebg) и служебные статусы ok/warn/fail/info.
func dashThemeVars(id string) string {
	t := ""
	for _, th := range dashThemes {
		if th.id == id {
			t = th.id
			break
		}
	}
	switch t {
	case "ocean":
		return `:root{--bg:#0a1620;--card:#0f1f2e;--card2:#14293c;--line:rgba(255,255,255,.08);--text:#dfe9f0;--muted:#7f96a8;--accent:#2dd4bf;--ok:#34d399;--warn:#fbbf24;--fail:#f87171;--info:#67e8f9;--glow:rgba(45,212,191,.10);--hover:rgba(45,212,191,.06);--barbg:#1b3448;--codebg:#152a3b}`
	case "forest":
		return `:root{--bg:#0c1410;--card:#12201a;--card2:#172a21;--line:rgba(255,255,255,.08);--text:#e0eae2;--muted:#8aa394;--accent:#4ade80;--ok:#34d399;--warn:#fbbf24;--fail:#f87171;--info:#86efac;--glow:rgba(74,222,128,.10);--hover:rgba(74,222,128,.06);--barbg:#1d3527;--codebg:#16291f}`
	case "plum":
		return `:root{--bg:#151020;--card:#1e1730;--card2:#261d3d;--line:rgba(255,255,255,.08);--text:#e6e0f0;--muted:#9d8fb4;--accent:#c084fc;--ok:#34d399;--warn:#fbbf24;--fail:#f87171;--info:#d8b4fe;--glow:rgba(192,132,252,.10);--hover:rgba(192,132,252,.06);--barbg:#322449;--codebg:#241b38}`
	case "graphite":
		return `:root{--bg:#111315;--card:#191c1f;--card2:#202428;--line:rgba(255,255,255,.08);--text:#e2e6e9;--muted:#929da6;--accent:#8fa3b8;--ok:#34d399;--warn:#fbbf24;--fail:#f87171;--info:#9cc3d5;--glow:rgba(143,163,184,.09);--hover:rgba(143,163,184,.06);--barbg:#2e353b;--codebg:#22262a}`
	case "light":
		return `:root{--bg:#f2f4f8;--card:#ffffff;--card2:#f7f9fc;--line:rgba(15,23,42,.10);--text:#1e293b;--muted:#5b6b7f;--accent:#4f6ef7;--ok:#0d9e6e;--warn:#b45309;--fail:#dc2626;--info:#0284c7;--glow:rgba(79,110,247,.08);--hover:rgba(79,110,247,.05);--barbg:#e2e8f0;--codebg:#eef2f7}`
	default: // midnight
		return `:root{--bg:#12161f;--card:#1a2030;--card2:#202839;--line:rgba(255,255,255,.07);--text:#e2e6f0;--muted:#8b93a5;--accent:#7c8cff;--ok:#34d399;--warn:#fbbf24;--fail:#f87171;--info:#7dd3fc;--glow:rgba(124,140,255,.10);--hover:rgba(124,140,255,.05);--barbg:#2a3145;--codebg:#232b3d}`
	}
}

// dashboardHTML — localhost-дашборд в стиле современных панелей мониторинга
// (v1.21.0, просьба: «сделать localhost в стиле современных dashboard с
// красивыми панелями виджетами и прочее»). Плитки-виджеты обзора, таблица
// хостов с цветными индикаторами CPU/RAM/диска, лента журнала и аудит.
// Данные обновляются живыми (fetch JSON без перезагрузки страницы).
// Какие разделы показывать — выбирается в Настройки → REST API и localhost
// (dashSections()); сервер рисует начальное содержимое, затем JS обновляет
// его каждые 5/12/20 с (без jQuery/CDN — страница работает офлайн).
func dashboardHTML() string {
	mode := "GUI"
	if daemonMode {
		mode = "фоновый режим"
	}
	showOv, showHs, showJr, showAu := dashSections()

	logo := ""
	if b := emailLogo(); len(b) > 0 {
		logo = "<img src=\"data:image/png;base64," + base64.StdEncoding.EncodeToString(b) + "\" width=\"34\" height=\"34\" style=\"border-radius:8px;vertical-align:middle\"> "
	}

	// начальная (серверная) отрисовка — страница содержательна ещё до
	// первого срабатывания JS (и в браузерах без JS)
	kpisHTML := ""
	if showOv {
		kpisHTML = kpiTilesHTML()
	}
	hostsHTML := ""
	if showHs {
		hostsHTML = hostRowsHTML()
	}
	jrHTML := ""
	if showJr {
		for _, e := range journalTail(60) {
			jrHTML += dashJournalLine(e.Time, dashJournalColor(e.Kind), e.Text)
		}
		if jrHTML == "" {
			jrHTML = dashEmptyLine("Событий пока нет")
		}
	}
	auHTML := ""
	if showAu {
		auHTML = auditRowsHTML(40)
	}

	// v1.24.0: тема дашборда (Настройки → REST API и localhost → «Тема дашборда»):
	// набор цветов вынесен в CSS-переменные — шесть тем на одном наборе правил.
	css := dashThemeVars(dashThemeID()) + `
*{box-sizing:border-box}
body{font-family:'Inter','Manrope','Segoe UI',Roboto,'Noto Sans',Arial,sans-serif;background:radial-gradient(1200px 500px at 70% -10%,var(--glow),transparent 60%),var(--bg);color:var(--text);margin:0;padding:22px 18px 30px}
.wrap{max-width:1180px;margin:0 auto}
.top{background:var(--card);border:1px solid var(--line);border-radius:16px;padding:14px 20px;margin-bottom:14px}
.toptbl{border:none;width:100%}
.toptbl td{border:none;padding:0;vertical-align:middle}
.top h1{font-size:19px;font-weight:600;margin:0;letter-spacing:.2px;display:inline-block}
.top .sub{color:var(--muted);font-size:12.5px;margin-top:3px}
.top .right{margin-left:auto;text-align:right;color:var(--muted);font-size:12.5px;line-height:1.6}
.pill{display:inline-block;padding:2px 10px;border-radius:999px;font-size:11.5px;font-weight:600;letter-spacing:.3px}
.pill-ok{background:rgba(52,211,153,.14);color:var(--ok)}
.pill-warn{background:rgba(251,191,36,.14);color:var(--warn)}
.pill-fail{background:rgba(248,113,113,.14);color:var(--fail)}
.pill-mute{background:rgba(139,147,165,.14);color:var(--muted)}
.grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(170px,1fr));gap:12px;margin-bottom:14px}
.tile{background:linear-gradient(180deg,var(--card2),var(--card));border:1px solid var(--line);border-radius:16px;padding:16px 18px}
.tile .num{font-size:27px;font-weight:600;line-height:1.15}
.tile .lbl{color:var(--muted);font-size:12.5px;margin-top:5px}
.tile.ok .num{color:var(--ok)} .tile.warn .num{color:var(--warn)} .tile.fail .num{color:var(--fail)} .tile.acc .num{color:var(--accent)}
.card{background:var(--card);border:1px solid var(--line);border-radius:16px;padding:16px 20px;margin-bottom:14px}
.card h2{font-size:13.5px;font-weight:600;color:var(--muted);letter-spacing:.6px;text-transform:uppercase;margin:0 0 12px 0}
table{border-collapse:collapse;width:100%;font-size:13px}
td,th{padding:8px 10px;border-bottom:1px solid var(--line);text-align:left;white-space:nowrap}
th{color:var(--muted);font-weight:600;font-size:12px;text-transform:uppercase;letter-spacing:.4px}
tr:last-child td{border-bottom:none}
tbody tr:hover td{background:var(--hover)}
.hostname{font-weight:600}
.hostip{color:var(--muted);font-size:11.5px}
.bar{background:var(--barbg);border-radius:6px;width:110px;height:9px;display:inline-block;vertical-align:middle;margin-right:8px}
.bar i{display:block;border-radius:6px;height:9px}
.pct{color:var(--muted);font-size:12px}
.jr{font-size:13px;line-height:1.65;max-height:380px;overflow-y:auto}
.jr div{padding:1px 0}
.jr .t{color:var(--muted);font-family:'JetBrains Mono','Consolas',monospace;font-size:11.5px}
.muted{color:var(--muted);font-size:12px}
a{color:var(--info);text-decoration:none}
a:hover{text-decoration:underline}
.links{display:flex;flex-wrap:wrap;gap:10px}
code{background:var(--codebg);border-radius:5px;padding:1px 6px;font-size:12px}
`
	var b strings.Builder
	b.WriteString(`<!doctype html>
<html lang="ru"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>RemoteAdmin — дашборд</title>
<style>` + css + `</style></head><body><div class="wrap">
<div class="top"><table class="toptbl"><tr><td>` + logo + `<h1>RemoteAdmin <span style="color:var(--accent)">` + AppVersion + `</span></h1>
<div class="sub" id="topinfo">режим: ` + mode + ` · хост: ` + htmlEscapeDash(osHostname()) + `</div></td>
<td class="right"><span class="pill pill-ok" id="livep">● живые данные</span><br><span id="updtime">—</span></td></tr></table></div>
`)

	if showOv {
		b.WriteString(`<div class="grid" id="kpis">` + kpisHTML + `</div>`)
	}
	if showHs {
		b.WriteString(`<div class="card"><h2>Хосты</h2>
<table id="hosttbl"><thead><tr><th>Хост</th><th>Статус</th><th>CPU</th><th>RAM</th><th>Диск</th><th>Load</th><th>Ядро</th><th>Аптайм</th><th>Обновления</th></tr></thead>
<tbody id="hostrows">` + hostsHTML + `</tbody></table></div>`)
	}
	if showJr {
		b.WriteString(`<div class="card"><h2>Журнал</h2><div class="jr" id="jrrows">` + jrHTML + `</div></div>`)
	}
	if showAu {
		b.WriteString(`<div class="card"><h2>Аудит</h2>
<table id="audittbl"><thead><tr><th>Время</th><th>Пользователь</th><th>Действие</th><th>Хосты</th><th>OK</th><th>Ошибки</th><th>Сек</th></tr></thead>
<tbody id="auditrows">` + auHTML + `</tbody></table></div>`)
	}

	b.WriteString(`<div class="card muted">JSON API: <span class="links">
<a href="/api/status">/api/status</a> · <a href="/api/hosts">/api/hosts</a> · <a href="/api/monitor">/api/monitor</a> · <a href="/api/journal">/api/journal</a> · <a href="/api/audit">/api/audit</a> · <a href="/metrics">/metrics</a> (Prometheus)</span><br><br>
Если страница не открывается — программа закрыта и фоновый режим не запущен.
Включите «Держать localhost работающим после закрытия окна» в Настройках → REST API и localhost,
или запустите <code>remoteadmin --scheduler-daemon</code> — тогда мониторинг и журнал останутся доступны здесь.</div>
<script>
` + dashJS(showOv, showHs, showJr, showAu) + `
</script></div></body></html>`)
	return b.String()
}

// dashJS — клиентская часть дашборда: живое обновление через fetch JSON
// (без перезагрузки страницы). Данные вставляются через textContent —
// имена хостов/команды не могут выполнить HTML/JS (XSS-безопасно).
func dashJS(showOv, showHs, showJr, showAu bool) string {
	var s strings.Builder
	s.WriteString(`
const $=id=>document.getElementById(id);
function el(tag,cls,text){const e=document.createElement(tag);if(cls)e.className=cls;if(text!==undefined&&text!==null)e.textContent=text;return e}
function bar(pct){const w=document.createElement('span');w.className='bar';const i=document.createElement('i');let c='#34d399';if(pct>=90)c='#f87171';else if(pct>=70)c='#fbbf24';i.style.background=c;i.style.width=Math.max(0,Math.min(100,pct))+'%';w.appendChild(i);const p=document.createElement('span');p.className='pct';p.textContent=Math.round(pct)+'%';const box=document.createElement('span');box.appendChild(w);box.appendChild(p);return box}
function pill(cls,text){const p=document.createElement('span');p.className='pill '+cls;p.textContent=text;return p}
function fmtNum(v,d){return Number(v||0).toFixed(d===undefined?1:d)}
function stamp(){$('updtime').textContent='обновлено '+new Date().toLocaleTimeString('ru-RU')}
function tile(num,lbl,cls){const t=document.createElement('div');t.className='tile '+(cls||'');const n=document.createElement('div');n.className='num';n.textContent=num;t.appendChild(n);const l=document.createElement('div');l.className='lbl';l.textContent=lbl;t.appendChild(l);return t}
function failBadge(){$('livep').className='pill pill-fail';$('livep').textContent='● нет связи'}
function okBadge(){$('livep').className='pill pill-ok';$('livep').textContent='● живые данные'}
function getJSON(url){return fetch(url,{cache:'no-store'}).then(r=>{if(!r.ok)throw new Error(r.status);return r.json()})}
`)
	if showOv {
		s.WriteString(`
function renderKPIs(mons,hostsTotal){
 const online=mons.filter(m=>m.online).length;
 const up=mons.filter(m=>m.online);
 const avg=k=>{if(!up.length)return 0;return up.reduce((a,m)=>a+(m[k]||0),0)/up.length};
 const maxDisk=up.reduce((a,m)=>Math.max(a,m.disk_pct||0),0);
 const grid=$('kpis');if(!grid)return;grid.textContent='';
 grid.appendChild(tile(hostsTotal,'хостов всего','acc'));
 grid.appendChild(tile(online+' / '+hostsTotal,'онлайн',online>0?'ok':'fail'));
 grid.appendChild(tile(fmtNum(avg('cpu_pct'))+'%','средний CPU'));
 grid.appendChild(tile(fmtNum(avg('ram_pct'))+'%','средняя RAM'));
 const dcls=maxDisk>=90?'fail':(maxDisk>=70?'warn':'');
 grid.appendChild(tile(Math.round(maxDisk)+'%','максимальный диск',dcls));
 const probs=up.filter(m=>(m.disk_pct||0)>=90||(m.ram_pct||0)>=95).length;
 if(probs>0)grid.appendChild(tile(probs,'требуют внимания','warn'));
}`)
	}
	if showHs {
		s.WriteString(`
function renderHosts(mons){
 const tb=$('hostrows');if(!tb)return;tb.textContent='';
 for(const m of mons){
  const tr=document.createElement('tr');
  const tdName=document.createElement('td');
  const nm=document.createElement('div');nm.className='hostname';nm.textContent=m.name||m.ip;
  const ip=document.createElement('div');ip.className='hostip';ip.textContent=m.ip;
  tdName.appendChild(nm);tdName.appendChild(ip);tr.appendChild(tdName);
  const tdSt=document.createElement('td');
  if(m.online)tdSt.appendChild(pill('pill-ok','онлайн'));
  else tdSt.appendChild(pill('pill-fail',(m.error||'нет связи').slice(0,60)));
  tr.appendChild(tdSt);
  for(const k of ['cpu_pct','ram_pct','disk_pct']){const td=document.createElement('td');td.appendChild(bar(m.online?(m[k]||0):0));tr.appendChild(td)}
  const tdL=document.createElement('td');tdL.textContent=m.online?fmtNum(m.load1,2):'—';tr.appendChild(tdL);
  const tdK=document.createElement('td');tdK.className='muted';tdK.textContent=m.kernel||'—';tr.appendChild(tdK);
  const tdU=document.createElement('td');tdU.textContent=m.uptime||'—';tr.appendChild(tdU);
  const tdO=document.createElement('td');tdO.className='muted';tdO.textContent=m.updates||'—';tr.appendChild(tdO);
  tb.appendChild(tr);
 }
 if(!mons.length){const tr=document.createElement('tr');const td=document.createElement('td');td.colSpan=9;td.className='muted';td.textContent='Хосты не добавлены';tr.appendChild(td);tb.appendChild(tr)}
}`)
	}
	if showJr {
		s.WriteString(`
const jrColors={ok:'#34d399',fail:'#f87171',err:'#f87171',warn:'#fbbf24',cmd:'#7dd3fc',accent:'#7c8cff',info:'#a8b3c9'};
function renderJournal(evs){
 const box=$('jrrows');if(!box)return;box.textContent='';
 for(const e of evs){
  const d=document.createElement('div');
  const t=document.createElement('span');t.className='t';t.textContent=e.time+' ';
  const m=document.createElement('span');m.style.color=jrColors[e.kind]||'#a8b3c9';m.textContent=e.text;
  d.appendChild(t);d.appendChild(m);box.appendChild(d);
 }
 if(!evs.length){const d=document.createElement('div');d.className='muted';d.textContent='Событий пока нет';box.appendChild(d)}
}`)
	}
	if showAu {
		s.WriteString(`
function renderAudit(list){
 const tb=$('auditrows');if(!tb)return;tb.textContent='';
 for(const a of list){
  const tr=document.createElement('tr');
  for(const kv of [['time','muted'],['user',''],['action','']]){
   const td=document.createElement('td');if(kv[1])td.className=kv[1];td.textContent=a[kv[0]]||'—';tr.appendChild(td)}
  const tdH=document.createElement('td');tdH.className='muted';tdH.textContent=(a.hosts||[]).join(', ')||'—';tr.appendChild(tdH);
  const tdOk=document.createElement('td');tdOk.textContent=a.ok||0;tr.appendChild(tdOk);
  const tdF=document.createElement('td');tdF.textContent=a.fail||0;tr.appendChild(tdF);
  const tdS=document.createElement('td');tdS.className='muted';tdS.textContent=a.seconds?a.seconds.toFixed(1):'—';tr.appendChild(tdS);
  tb.appendChild(tr);
 }
 if(!list.length){const tr=document.createElement('tr');const td=document.createElement('td');td.colSpan=7;td.className='muted';td.textContent='Записей нет';tr.appendChild(td);tb.appendChild(tr)}
}`)
	}
	s.WriteString(`
let hostsTotal=0;
async function tickStatus(){
 try{const st=await getJSON('/api/status');hostsTotal=st.hosts||0;
 const inf=$('topinfo');if(inf)inf.textContent='режим: '+(st.mode==='gui'?'программа открыта':'фоновый режим')+' · версия '+st.version+' · хост: '+st.hostname;
 okBadge()}catch(e){failBadge()}
}
async function tickMonitor(){
 try{const m=await getJSON('/api/monitor');okBadge();
 `)
	if showOv {
		s.WriteString(`renderKPIs(m,hostsTotal);`)
	}
	if showHs {
		s.WriteString(`renderHosts(m);`)
	}
	s.WriteString(`stamp()}catch(e){failBadge()}
}
`)
	if showJr {
		s.WriteString(`
async function tickJournal(){try{const j=await getJSON('/api/journal?n=60');renderJournal(j);stamp()}catch(e){failBadge()}}`)
	}
	if showAu {
		s.WriteString(`
async function tickAudit(){try{const a=await getJSON('/api/audit?n=40');renderAudit(a);stamp()}catch(e){failBadge()}}`)
	}
	s.WriteString(`
function runAll(){tickStatus();tickMonitor();
`)
	if showJr {
		s.WriteString(`tickJournal();`)
	}
	if showAu {
		s.WriteString(`tickAudit();`)
	}
	s.WriteString(`}
function visible(){return document.visibilityState!=='hidden'}
setInterval(()=>{if(visible())tickMonitor()},5000);
setInterval(()=>{if(visible())tickStatus()},15000);
`)
	if showJr {
		s.WriteString(`setInterval(()=>{if(visible())tickJournal()},12000);
`)
	}
	if showAu {
		s.WriteString(`setInterval(()=>{if(visible())tickAudit()},20000);
`)
	}
	s.WriteString(`runAll();
`)
	return s.String()
}

// dashJournalColor — цвет строки журнала на дашборде.
func dashJournalColor(kind string) string {
	switch kind {
	case "ok":
		return "#34d399"
	case "fail", "err":
		return "#f87171"
	case "warn":
		return "#fbbf24"
	case "cmd":
		return "#7dd3fc"
	case "accent":
		return "#7c8cff"
	}
	return "#a8b3c9"
}

func dashJournalLine(time, color, text string) string {
	return fmt.Sprintf("<div><span class=\"t\">%s</span> <span style=\"color:%s\">%s</span></div>",
		htmlEscapeDash(time), color, htmlEscapeDash(text))
}

func dashEmptyLine(text string) string {
	return "<div class=\"muted\">" + htmlEscapeDash(text) + "</div>"
}

// kpiTilesHTML — начальная (серверная) отрисовка плиток обзора; после
// первого тика JS обновляет их из /api/monitor.
func kpiTilesHTML() string {
	cache := monCacheGet()
	total := len(store.State.Hosts)
	online, sumCPU, sumRAM := 0, 0.0, 0.0
	maxDisk := 0.0
	probs := 0
	for _, h := range store.State.Hosts {
		st, ok := cache[h.IP]
		if !ok || st.Err != "" {
			continue
		}
		online++
		sumCPU += st.CPUPct
		sumRAM += st.MemPct
		if st.DiskPct > maxDisk {
			maxDisk = st.DiskPct
		}
		if st.DiskPct >= 90 || st.MemPct >= 95 {
			probs++
		}
	}
	avgCPU, avgRAM := 0.0, 0.0
	if online > 0 {
		avgCPU = sumCPU / float64(online)
		avgRAM = sumRAM / float64(online)
	}
	onlineCls := "ok"
	if online == 0 && total > 0 {
		onlineCls = "fail"
	}
	diskCls := ""
	if maxDisk >= 90 {
		diskCls = "fail"
	} else if maxDisk >= 70 {
		diskCls = "warn"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "<div class=\"tile acc\"><div class=\"num\">%d</div><div class=\"lbl\">хостов всего</div></div>", total)
	fmt.Fprintf(&b, "<div class=\"tile %s\"><div class=\"num\">%d / %d</div><div class=\"lbl\">онлайн</div></div>", onlineCls, online, total)
	fmt.Fprintf(&b, "<div class=\"tile\"><div class=\"num\">%.1f%%</div><div class=\"lbl\">средний CPU</div></div>", avgCPU)
	fmt.Fprintf(&b, "<div class=\"tile\"><div class=\"num\">%.1f%%</div><div class=\"lbl\">средняя RAM</div></div>", avgRAM)
	fmt.Fprintf(&b, "<div class=\"tile %s\"><div class=\"num\">%.0f%%</div><div class=\"lbl\">максимальный диск</div></div>", diskCls, maxDisk)
	if probs > 0 {
		fmt.Fprintf(&b, "<div class=\"tile warn\"><div class=\"num\">%d</div><div class=\"lbl\">требуют внимания</div></div>", probs)
	}
	return b.String()
}

// hostRowsHTML — начальная (серверная) отрисовка таблицы хостов.
func hostRowsHTML() string {
	cache := monCacheGet()
	var rows strings.Builder
	for _, h := range store.State.Hosts {
		st, ok := cache[h.IP]
		// имя и IP экранируются — имя хоста из импорта не может выполнить HTML
		name := htmlEscapeDash(h.DisplayName())
		ipEsc := htmlEscapeDash(h.IP)
		if !ok {
			rows.WriteString(fmt.Sprintf("<tr><td><div class=\"hostname\">%s</div><div class=\"hostip\">%s</div></td><td><span class=\"pill pill-mute\">нет данных</span></td><td colspan=\"7\" class=\"muted\">мониторинг соберёт метрики при первом опросе</td></tr>", name, ipEsc))
			continue
		}
		if st.Err != "" {
			rows.WriteString(fmt.Sprintf("<tr><td><div class=\"hostname\">%s</div><div class=\"hostip\">%s</div></td><td><span class=\"pill pill-fail\">ошибка</span></td><td colspan=\"7\" class=\"muted\">%s</td></tr>", name, ipEsc, htmlEscapeDash(st.Err)))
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
			return fmt.Sprintf("<span class=\"bar\"><i style=\"background:%s;width:%.0f%%\"></i></span> <span class=\"pct\">%.0f%%</span>", col, pct, pct)
		}
		upd := "—"
		if !daemonMode {
			upd = updatesText(h.IP)
		}
		rows.WriteString(fmt.Sprintf(
			"<tr><td><div class=\"hostname\">%s</div><div class=\"hostip\">%s</div></td>"+
				"<td><span class=\"pill pill-ok\">онлайн</span></td>"+
				"<td>%s</td><td>%s</td><td>%s</td><td>%.2f</td><td class=\"muted\">%s</td><td>%s</td><td class=\"muted\">%s</td></tr>",
			name, ipEsc, bar(st.CPUPct), bar(st.MemPct), bar(st.DiskPct), st.Load1,
			htmlEscapeDash(st.Kernel), htmlEscapeDash(humanUptime(st.UpSec)), htmlEscapeDash(upd)))
	}
	if rows.Len() == 0 {
		rows.WriteString("<tr><td colspan=\"9\" class=\"muted\">Хосты не добавлены</td></tr>")
	}
	return rows.String()
}

// auditRowsHTML — начальная (серверная) отрисовка таблицы аудита.
func auditRowsHTML(n int) string {
	all := auditReadAll()
	if len(all) > n {
		all = all[len(all)-n:]
	}
	var b strings.Builder
	for i := len(all) - 1; i >= 0; i-- {
		a := all[i]
		detail := a.Details
		if detail != "" {
			detail = " — " + detail
		}
		fmt.Fprintf(&b,
			"<tr><td class=\"muted\">%s</td><td>%s</td><td>%s%s</td><td class=\"muted\">%s</td><td>%d</td><td>%d</td><td class=\"muted\">%.1f</td></tr>",
			htmlEscapeDash(a.Time), htmlEscapeDash(a.User), htmlEscapeDash(a.Action),
			htmlEscapeDash(detail), htmlEscapeDash(strings.Join(a.Hosts, ", ")),
			a.OK, a.Fail, a.Seconds)
	}
	if b.Len() == 0 {
		b.WriteString("<tr><td colspan=\"7\" class=\"muted\">Записей нет</td></tr>")
	}
	return b.String()
}

func htmlEscapeDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "—"
	}
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	return r.Replace(s)
}

// ---------- фоновый сборщик метрик (демон) ----------

var (
	daemonAlertMu sync.Mutex
	daemonAlerted = map[string]bool{}
)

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
							if st.DiskPct >= float64(thr) {
								// v1.20.0: запись в map под мьютексом — одновременные
								// записи из горутин хостов убивали процесс
								// (fatal error: concurrent map writes)
								daemonAlertMu.Lock()
								first := !daemonAlerted["disk:"+ip]
								daemonAlerted["disk:"+ip] = true
								daemonAlertMu.Unlock()
								if first {
									goSafe("демон: алерт", func() { sendMonitorAlert(ip, "disk", st.DiskPct, thr) })
								}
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
