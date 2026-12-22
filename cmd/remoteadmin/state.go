package main

import (
        "encoding/json"
        "errors"
        "fmt"
        "os"
        "path/filepath"
        "regexp"
        "strconv"
        "strings"
        "sync"
        "time"
)

// ---------- shared data model ----------

type HostEntry struct {
        IP     string   `json:"ip"`
        Name   string   `json:"name,omitempty"` // пользовательское имя («web-1»); пусто = показываем IP
        Group  string   `json:"group"`
        Status string   `json:"status,omitempty"` // "", "ok", "fail", "warn", "run"
        Tags   []string `json:"tags,omitempty"`   // метки для фильтрации («prod», «web»)
        Fav    bool     `json:"fav,omitempty"`    // избранное (звёздочка)
        Env    string   `json:"env,omitempty"`    // среда: "", "Тест", "Стейдж", "Продакшен" — цветной бейдж рядом с хостом
        Notes  string   `json:"notes,omitempty"` // v1.25.0: административные заметки (вкладка «Заметки» карточки компьютера)
}

// hostEnvs — список сред окружения: используется в редакторе хоста,
// в списках и в подтверждениях запуска.
var hostEnvs = []string{"", "Тест", "Стейдж", "Продакшен"}

// envColor — цвет бейджа среды (списки, строка цели, сводки запуска).
func envColor(env string) string {
        switch env {
        case "Продакшен":
                return "#ef4444" // красный — боевые серверы, осторожно
        case "Стейдж":
                return "#f59e0b" // янтарь
        case "Тест":
                return "#10b981" // зелёный — можно экспериментировать
        }
        return ""
}

// envBadge — Pango-markup бейджа среды для списков.
func envBadge(env string) string {
        if env == "" {
                return ""
        }
        return " <span background='" + envColor(env) + "' foreground='#0b0e14'> " + env + " </span>"
}

// DisplayName возвращает имя хоста, а если оно не задано — IP.
func (h HostEntry) DisplayName() string {
        if s := strings.TrimSpace(h.Name); s != "" {
                return s
        }
        return h.IP
}

type PlaybookTask struct {
        Type           string   `json:"type"`             // command|script|copy|replace|replace_with_cmds|edit|service|package
        Source         string   `json:"source,omitempty"` // команда / путь / имя службы / список пакетов
        Action         string   `json:"action,omitempty"` // действие для service/package (restart|install|…)
        Dest           string   `json:"dest,omitempty"`
        Search         string   `json:"search,omitempty"`
        Replace        string   `json:"replace,omitempty"`
        RestartService string   `json:"restart_service,omitempty"`
        PostCommands   []string `json:"post_commands,omitempty"`
        Root           bool     `json:"root,omitempty"`
        RunIf          string   `json:"run_if,omitempty"` // always | on_success | on_failure | rc:N

        // --- управление выполнением (v1.9.0) ---
        Name          string `json:"name,omitempty"`        // осмысленное название шага («Собрать SMART-показатели»)
        TimeoutSec    int    `json:"timeout_sec,omitempty"` // 0 = общий ExecTimeout
        AllowRetry    bool   `json:"allow_retry,omitempty"` // «Разрешён повторный запуск»
        RetryCount    int    `json:"retry_count,omitempty"` // авто-повторы (0 = без повторов)
        RetryDelaySec int    `json:"retry_delay_sec,omitempty"`
}

// StepTitle — имя шага; если не задано — обычное описание.
func (t PlaybookTask) StepTitle() string {
        if s := strings.TrimSpace(t.Name); s != "" {
                return s
        }
        return t.Describe()
}

// stepCommand — рабочая строка шага (вторая строка, моноширинно).
func (t PlaybookTask) stepCommand() string {
        switch t.Type {
        case "command":
                return t.Source
        case "script":
                return "sh " + filepath.Base(t.Source)
        case "copy":
                return filepath.Base(t.Source) + " → " + t.Dest
        case "replace":
                return filepath.Base(t.Source) + " → " + t.Dest
        case "replace_with_cmds":
                s := filepath.Base(t.Source) + " → " + t.Dest
                if len(t.PostCommands) > 0 {
                        s += fmt.Sprintf(" + %d команд", len(t.PostCommands))
                }
                return s
        case "edit":
                return "sed " + t.Source + " (" + t.Search + " → " + t.Replace + ")"
        case "service":
                act := t.Action
                if act == "" {
                        act = "restart"
                }
                return "systemctl " + act + " " + t.Source
        case "package":
                act := t.Action
                if act == "" {
                        act = "install"
                }
                return act + " " + t.Source
        }
        return t.Source
}

// runIfAllows проверяет, разрешено ли запускать шаг с условием v после
// предыдущего шага (prevErr — был ли сбой, prevRC — код возврата).
func runIfAllows(v string, prevErr bool, prevRC int) bool {
        switch v {
        case "", "always":
                return true
        case "on_success":
                return !prevErr
        case "on_failure":
                return prevErr
        }
        if strings.HasPrefix(v, "rc:") {
                want, err := strconv.Atoi(strings.TrimPrefix(v, "rc:"))
                if err != nil {
                        return true
                }
                rc := prevRC
                if prevErr && rc == 0 {
                        rc = 1
                }
                return rc == want
        }
        return true
}

// errPolicyRu — человеческое имя политики ошибки.
func errPolicyRu(v string) string {
        switch v {
        case "continue":
                return "продолжить"
        case "ask":
                return "спросить"
        default:
                return "остановиться"
        }
}

// effectiveErrPolicy — политика ошибки с учётом старой галочки «Прервать при ошибке».
func (s *State) effectiveErrPolicy() string {
        if s.PlaybookErrPolicy != "" {
                return s.PlaybookErrPolicy
        }
        if s.PlaybookContinueOnError {
                return "continue"
        }
        return "stop"
}

// effectiveParallel — лимит параллелизма плейбука.
func (s *State) effectiveParallel() int {
        if s.PlaybookParallel > 0 {
                return s.PlaybookParallel
        }
        if s.Settings.MaxParallel > 0 {
                return s.Settings.MaxParallel
        }
        return 8
}

// runIfRu — русское имя условия выполнения задачи.
func runIfRu(v string) string {
        switch v {
        case "on_success":
                return "⏯ если предыдущая успешна"
        case "on_failure":
                return "⏯ если предыдущая упала"
        }
        if strings.HasPrefix(v, "rc:") {
                return "⏯ при коде возврата " + strings.TrimPrefix(v, "rc:")
        }
        return ""
}

// Describe — короткая строка для таблицы (без переносов).
func (t PlaybookTask) Describe() string {
        full := t.DescribeFull()
        if len(full) > 72 {
                full = full[:72] + "…"
        }
        return full
}

// DescribeFull — полное описание задачи (для всплывающей подсказки в таблице):
// команда не обрезается, виден весь текст.
func (t PlaybookTask) DescribeFull() string {
        pre := runIfRu(t.RunIf)
        if pre != "" {
                pre += "  "
        }
        switch t.Type {
        case "command":
                return pre + "▶ Команда: " + strings.TrimSpace(t.Source)
        case "script":
                return pre + "📜 Скрипт: " + filepath.Base(t.Source)
        case "copy":
                return pre + "📋 Копировать: " + filepath.Base(t.Source) + " → " + t.Dest
        case "replace":
                return pre + "🔄 Заменить файл: " + filepath.Base(t.Source) + " → " + t.Dest
        case "replace_with_cmds":
                s := pre + "📁 Заменить + команды: " + filepath.Base(t.Source) + " → " + t.Dest
                if len(t.PostCommands) > 0 {
                        s += "  |  " + t.PostCommands[0]
                        if len(t.PostCommands) > 1 {
                                s += fmt.Sprintf(" (+%d)", len(t.PostCommands)-1)
                        }
                }
                return s
        case "edit":
                s := pre + "✏️ Редактировать: " + t.Source
                if t.RestartService != "" {
                        s += " + restart " + t.RestartService
                }
                return s
        case "service":
                return pre + "⚙ Служба: " + serviceActionRu(t.Action) + " " + t.Source
        case "package":
                return pre + "📦 Пакеты: " + pkgActionRu(t.Action) + " " + t.Source
        }
        return "? " + t.Type
}

// isDangerous reports whether the task may break the system
// and requires a confirmation dialog.
func (t PlaybookTask) isDangerous() bool {
        switch t.Type {
        case "replace", "replace_with_cmds":
                return true
        case "edit":
                return t.RestartService != ""
        case "service":
                return t.Action == "stop" || t.Action == "disable"
        case "package":
                return t.Action == "remove"
        }
        return false
}

// serviceActionRu / pkgActionRu — русские подписи действий служб и пакетов.
func serviceActionRu(a string) string {
        switch a {
        case "start":
                return "запустить"
        case "stop":
                return "остановить"
        case "restart":
                return "перезапустить"
        case "reload":
                return "reload"
        case "status":
                return "статус"
        case "enable":
                return "в автозагрузку"
        case "disable":
                return "из автозагрузки"
        }
        if a == "" {
                return "перезапустить"
        }
        return a
}

func pkgActionRu(a string) string {
        switch a {
        case "install":
                return "установить"
        case "remove":
                return "удалить"
        case "upgrade":
                return "обновить все"
        case "info":
                return "инфо"
        }
        if a == "" {
                return "установить"
        }
        return a
}

type Template struct {
        Name        string         `json:"name"`
        Description string         `json:"description,omitempty"`
        Tasks       []PlaybookTask `json:"tasks"`
}

type ChainStep struct {
        Template  string   `json:"template"`
        OnSuccess string   `json:"on_success"` // continue | stop
        OnFailure string   `json:"on_failure"` // stop | continue | rollback
        Rollback  []string `json:"rollback,omitempty"`
}

func (c ChainStep) Describe(tplName string) string {
        r := "▶ " + tplName
        if c.OnFailure == "rollback" && len(c.Rollback) > 0 {
                r += " (rollback: " + c.Rollback[0] + ")"
        }
        return r
}

type Chain struct {
        Name       string      `json:"name"`
        Steps      []ChainStep `json:"steps"`
        LastRun    string      `json:"last_run,omitempty"`    // «дата время» последнего запуска (v1.16.0)
        LastStatus string      `json:"last_status,omitempty"` // ok | fail | partial (v1.16.0)
        LastDetail string      `json:"last_detail,omitempty"` // краткий итог («шаг 3: 2 ошибок») (v1.16.0)
}

type ReportEntry struct {
        Time   string `json:"time"`
        Task   string `json:"task"`
        Host   string `json:"host"`
        Status string `json:"status"` // OK | FAIL | WARN
        Output string `json:"output"`
}

type Settings struct {
        Theme           string  `json:"theme"`           // dark | light
        Opacity         float64 `json:"opacity"`         // 0.50..1.00
        ConnectTimeout  int     `json:"connect_timeout"` // sec
        ExecTimeout     int     `json:"exec_timeout"`    // sec
        MaxParallel     int     `json:"max_parallel"`    // workers
        Retries         int     `json:"retries"`
        StrictHostKey   string  `json:"strict_hostkey"` // ask | accept-new | no
        ConfirmDanger   bool    `json:"confirm_danger"`
        MassConfirmMin  int     `json:"mass_confirm_min"` // массовое изменение: подтверждение от N хостов (0 = выключено)
        MonitorInterval int     `json:"monitor_interval"` // sec
        Notifications   bool    `json:"notifications"`

        // --- REST API (v1.16.0): мониторинг/журнал в браузере на localhost ---
        APIEnabled bool   `json:"api_enabled,omitempty"`
        APIPort    int    `json:"api_port,omitempty"`  // по умолчанию 8087
        APIHost    string `json:"api_host,omitempty"`  // 127.0.0.1 (по умолчанию) или 0.0.0.0
        APIToken   string `json:"api_token,omitempty"` // v1.20.0: токен доступа при привязке не на 127.0.0.1 (иначе API открыт всей сети)

        // --- localhost-дашборд (v1.21.0): что показывать в браузере и работа в фоне ---
        DashOverview    bool   `json:"dash_overview,omitempty"`     // плитки-виджеты (обзор)
        DashHosts       bool   `json:"dash_hosts,omitempty"`        // таблица хостов
        DashJournal     bool   `json:"dash_journal,omitempty"`      // лента журнала
        DashAudit       bool   `json:"dash_audit,omitempty"`        // таблица аудита
        DashSectionsSet bool   `json:"dash_sections_set,omitempty"` // false = ещё не настраивалось → стандартный набор
        DashKeepAlive   bool   `json:"dash_keep_alive,omitempty"`   // localhost продолжает работать после закрытия окна (фоновый процесс)
        DashTheme       string `json:"dash_theme,omitempty"`        // v1.24.0: тема дашборда (midnight/ocean/forest/plum/graphite/light)
        WebhookURL      string `json:"webhook_url,omitempty"`
        NotifyFailOnly  bool   `json:"notify_fail_only,omitempty"`
        EmailSMTP       string `json:"email_smtp,omitempty"`          // host:port
        EmailSSL        bool   `json:"email_ssl,omitempty"`           // TLS сразу (порт 465)
        EmailNoVerify   bool   `json:"email_tls_no_verify,omitempty"` // не проверять TLS-сертификат сервера (корпоративные/самоподписанные CA)
        EmailCAFile     string `json:"email_ca_file,omitempty"`       // v1.20.0: файл корпоративного CA (PEM) — корректная замена «не проверять TLS»
        EmailUser       string `json:"email_user,omitempty"`
        EmailPass       string `json:"email_pass,omitempty"`
        EmailFrom       string `json:"email_from,omitempty"`
        EmailTo         string `json:"email_to,omitempty"`

        // --- e-mail события (v1.16.0): какие задачи шлют письма ---
        EmailOnScheduler bool   `json:"email_on_scheduler,omitempty"`   // задачи планировщика (⏰)
        EmailOnPlaybook  bool   `json:"email_on_playbook,omitempty"`    // ручные запуски (плейбук/шаблоны/действия)
        EmailOnChains    bool   `json:"email_on_chains,omitempty"`      // сценарии (бывшие цепочки)
        EmailOnDisk      bool   `json:"email_on_disk,omitempty"`        // диск переполняется (мониторинг)
        EmailDiskThr     int    `json:"email_disk_threshold,omitempty"` // порог занятости диска, % (0 = 90)
        EmailDigest      bool   `json:"email_digest,omitempty"`         // ежедневная сводка «как дела у хостов»
        EmailDigestTime  string `json:"email_digest_time,omitempty"`    // "08:00"
        EmailHTML        bool   `json:"email_html,omitempty"`           // письма с логотипом (HTML); false = простой текст
        LastDigestDate   string `json:"last_digest_date,omitempty"`     // дата последней ежедневной сводки

        // --- v1.25.0 «Enterprise Desktop 2.0» ---
        SidebarCollapsed bool           `json:"sidebar_collapsed,omitempty"` // сайдбар 64px (только иконки)
        HostCols         []string       `json:"host_cols,omitempty"`         // видимые колонки таблицы хостов ( hosts_columns.go )
        DashWidgets      []WidgetConfig `json:"dash_widgets,omitempty"`      // видимость/порядок виджетов «Обзора» (dashboard.go)
}

// WidgetConfig — конфигурация виджета страницы «Обзор» (v1.25.0, Этап 3
// ТЗ «Новый дизайн»): видимость и порядок настраиваются в диалоге
// «Виджеты» (список с чекбоксами и кнопками ↑/↓), хранится в state.json.
type WidgetConfig struct {
        ID      string `json:"id"`
        Visible bool   `json:"visible"`
        Order   int    `json:"order"`
}

func defaultSettings() Settings {
        return Settings{
                Theme:           "dark",
                Opacity:         0.85,
                ConnectTimeout:  10,
                ExecTimeout:     120,
                MaxParallel:     8,
                Retries:         2,
                StrictHostKey:   "ask",
                ConfirmDanger:   true,
                MassConfirmMin:  10,
                MonitorInterval: 5,
                Notifications:   true,
        }
}

// dashSections — какие разделы показывать на localhost-дашборде.
// v1.21.0: если пользователь ещё не настраивал выбор (старый state.json),
// действует стандартный набор: Обзор + Хосты + Журнал (Аудит скрыт).
func dashSections() (overview, hosts, journal, audit bool) {
        s := store.State.Settings
        if !s.DashSectionsSet {
                return true, true, true, false
        }
        return s.DashOverview, s.DashHosts, s.DashJournal, s.DashAudit
}

type State struct {
        Version         int               `json:"version"`
        Hosts           []HostEntry       `json:"hosts"`
        Groups          []string          `json:"groups,omitempty"` // созданные пользователем группы (в т.ч. пустые)
        Playbook        []PlaybookTask    `json:"playbook"`
        Templates       []Template        `json:"templates"`
        PresetsSeeded   bool              `json:"presets_seeded,omitempty"`    // пресетные шаблоны уже добавлены
        PresetsSeededV2 bool              `json:"presets_seeded_v2,omitempty"` // вторая волна пресетов (v1.7.0)
        PresetsSeededV3 bool              `json:"presets_seeded_v3,omitempty"` // третья волна пресетов (v1.15.0)
        Chains          []Chain           `json:"chains"`
        Schedules       []Schedule        `json:"schedules,omitempty"` // планировщик задач
        Reports         []ReportEntry     `json:"reports"`
        Settings        Settings          `json:"settings"`
        Username        string            `json:"username"`
        Password        string            `json:"password,omitempty"`
        RootPass        string            `json:"root_password,omitempty"`
        KeyPath         string            `json:"key_path,omitempty"`
        KeyPass         string            `json:"key_passphrase,omitempty"`
        UseRoot         bool              `json:"use_root"`
        LastOutput      map[string]string `json:"last_output,omitempty"`
        Session         SessionState      `json:"session,omitempty"`        // геометрия окна и выбор при последнем выходе
        QuickCmdHist    []string          `json:"quick_cmd_hist,omitempty"` // история быстрых команд (v1.15.0: видно в панели и сохраняется)
        QuickSnippets   []string          `json:"quick_snippets,omitempty"` // сниппеты быстрых команд (v1.22.0: выпадающий список сохранённых команд)

        // --- плейбук: цели, переменные, политика ошибок (v1.7.0) ---
        PlaybookHosts           []string                     `json:"playbook_hosts,omitempty"`             // выбранные хосты прямо в плейбуке
        PlaybookVars            map[string]string            `json:"playbook_vars,omitempty"`              // глобальные переменные {{ var }}
        PlaybookHostVars        map[string]map[string]string `json:"playbook_host_vars,omitempty"`         // переменные конкретных хостов
        PlaybookContinueOnError bool                         `json:"playbook_continue_on_error,omitempty"` // false = прервать при ошибке (по умолчанию)

        // --- менеджер секретов (v1.8.0): {{ secret:имя }}; значения AES-256-GCM ---
        Secrets map[string]string `json:"secrets,omitempty"`

        // --- плейбук v1.9.0: метаданные и управление выполнения ---
        PlaybookName          string `json:"playbook_name,omitempty"`            // название плейбука
        PlaybookDescription   string `json:"playbook_description,omitempty"`     // описание
        PlaybookParallel      int    `json:"playbook_parallel,omitempty"`        // одновременные хосты (0 = из настроек)
        PlaybookRunTimeoutSec int    `json:"playbook_run_timeout_sec,omitempty"` // общий таймаут (0 = без лимита)
        PlaybookErrPolicy     string `json:"playbook_err_policy,omitempty"`      // stop | continue | ask

        // --- терминалы (v1.12.0): false (по умолчанию) = отдельные окна,
        // которые можно перемещать/сворачивать/разворачивать; true = сетка ---
        TermGrid bool `json:"term_grid,omitempty"`

        // --- веб-панели (v1.24.0): плитки-ссылки на веб-интерфейсы
        // (Grafana, Zabbix, веб-консоли, админки). Пароли — в PanelPasses,
        // шифруются AES-256-GCM (как SSH-пароли) ---
        WebPanels   []WebPanel        `json:"web_panels,omitempty"`
        PanelPasses map[string]string `json:"panel_passes,omitempty"`
}

// WebPanel — одна плитка вкладки «Веб-панели» (v1.24.0).
type WebPanel struct {
        ID    string `json:"id"`             // случайный идентификатор (имя файла иконки, ключ пароля)
        Type  string `json:"type"`           // Веб-интерфейс | Мониторинг | Админ-панель | Облако и почта | Документация | Другое
        Name  string `json:"name"`           // отображаемое название
        Group string `json:"group,omitempty"` // группировка плиток (пусто = «Без группы»)
        URL   string `json:"url"`            // адрес, открывается в браузере
        Auth  bool   `json:"auth,omitempty"`  // «требуется авторизация» — хранит логин/пароль
        User  string `json:"user,omitempty"`  // логин
        Icon  string `json:"icon,omitempty"`  // путь к закэшированной иконке (favicon) ресурса
}

// SessionState — «последняя сессия»: запоминается при закрытии программы,
// восстанавливается при следующем запуске (размер/позиция окна, вкладка,
// выделенные хосты и выбранная группа).
type SessionState struct {
        W             int            `json:"w"`
        H             int            `json:"h"`
        X             int            `json:"x"`
        Y             int            `json:"y"`
        Maximized     bool           `json:"maximized,omitempty"`
        Nav           string         `json:"nav,omitempty"`
        SelectedHosts []string       `json:"selected_hosts,omitempty"`
        Group         string         `json:"group,omitempty"`
        Paned         map[string]int `json:"paned,omitempty"` // положения разделителей панелей (делители можно таскать мышью)
}

// panedPos — сохранённое положение разделителя (0 = не сохранено).
func (s SessionState) panedPos(name string) int {
        if s.Paned == nil {
                return 0
        }
        return s.Paned[name]
}

// ---------- state manager ----------

type StateStore struct {
        // v1.20.0: RWMutex и блокировка на ВСЕХ методах — раньше FindHost,
        // UpdateHost, RemoveHosts, ToggleFav, Groups, expandVars и чтение
        // Settings шли без замка, при этом их читали HTTP-хендлеры REST и
        // горутины раннера, а UI писал. RemoveHosts фильтровал слайс in-place
        // ([:0]) — общий backing array портил shallow copy в Save.
        mu    sync.RWMutex
        path  string
        State State
}

var store *StateStore

func configDir() (string, error) {
        if d := os.Getenv("XDG_CONFIG_HOME"); d != "" {
                return filepath.Join(d, AppName), nil
        }
        home, err := os.UserHomeDir()
        if err != nil {
                return "", err
        }
        return filepath.Join(home, ".config", AppName), nil
}

// auditPath — путь к файлу журнала аудита (кто/когда/что/на каких хостах).
func auditPath() string {
        dir, err := configDir()
        if err != nil {
                return ""
        }
        return filepath.Join(dir, "audit.jsonl")
}

func initStateStore() error {
        dir, err := configDir()
        if err != nil {
                return err
        }
        if err := os.MkdirAll(dir, 0700); err != nil {
                return err
        }
        store = &StateStore{path: filepath.Join(dir, "state.json")}
        store.State.Version = 2
        store.State.Settings = defaultSettings()
        store.State.LastOutput = map[string]string{}
        store.load()
        return nil
}

func (s *StateStore) load() {
        data, err := os.ReadFile(s.path)
        if err != nil {
                if !os.IsNotExist(err) {
                        // v1.20.0: ошибки чтения (кроме «файла нет») не глотались молча
                        logf("fail", "⚠ %s не прочитан: %v — начинаем с пустого состояния", s.path, err)
                }
                return
        }
        // весь файл шифруется мастер-паролем: запоминаем сырые байты,
        // разблокировка — позже (после gtk.Init, диалогом ввода пароля)
        if stateFileIsEncrypted(data) {
                masterStateSet(true, true, data)
                return
        }
        s.applyLoadedJSON(data)
}

// applyLoadedJSON разбирает и применяет JSON состояния (уже расшифрованный).
func (s *StateStore) applyLoadedJSON(data []byte) {
        var st State
        if err := json.Unmarshal(data, &st); err != nil {
                // Legacy python remote_admin.py format: hosts stored as
                // []string "group:ip" — unmarshalling into []HostEntry fails,
                // so retry with the old shape and convert.
                var legacy struct {
                        Hosts    []string `json:"hosts"`
                        Username string   `json:"username,omitempty"`
                        Password string   `json:"password,omitempty"`
                        UseRoot  bool     `json:"use_root,omitempty"`
                }
                if err2 := json.Unmarshal(data, &legacy); err2 != nil || len(legacy.Hosts) == 0 {
                        // v1.20.0: битый state.json — раньше молча оставалось пустое
                        // состояние, и ближайший Save затирал файл безвозвратно.
                        // Теперь сохраняем копию state.json.bak и предупреждаем.
                        if bakErr := os.WriteFile(s.path+".bak", data, 0600); bakErr == nil {
                                logf("fail", "⚠ state.json не разобран — копия сохранена как state.json.bak, данные не потеряны")
                        } else {
                                logf("fail", "⚠ state.json не разобран, копию сохранить не удалось: %v", bakErr)
                        }
                        return
                }
                st = State{Version: 2, Settings: defaultSettings(), LastOutput: map[string]string{},
                        // v1.22.0 (дорожная карта, P0): безопасный таймаут запуска
                        // плейбука по умолчанию — 300 с, а не «без лимита»
                        PlaybookRunTimeoutSec: 300}
                for _, raw := range legacy.Hosts {
                        g, ip := splitLegacyHost(raw)
                        if strings.TrimSpace(ip) == "" {
                                continue
                        }
                        st.Hosts = append(st.Hosts, HostEntry{IP: ip, Group: g})
                }
                st.Username = legacy.Username
                st.Password = legacy.Password
                st.UseRoot = legacy.UseRoot
                s.State = st
                return
        }
        // v1.25.0: Settings больше не сравним (срезы HostCols/DashWidgets),
        // нулевое значение определяем по ключевым полям — как раньше,
        // старый state.json без блока settings получает дефолты.
        if st.Settings.Theme == "" && st.Settings.ConnectTimeout == 0 {
                st.Settings = defaultSettings()
        }
        if st.Version == 0 {
                st.Version = 2
        }
        if st.LastOutput == nil {
                st.LastOutput = map[string]string{}
        }
        if st.Groups == nil {
                st.Groups = []string{}
        }
        // migrate legacy format: hosts stored as []string "group:ip"
        var legacy struct {
                Hosts []json.RawMessage `json:"hosts"`
        }
        if err := json.Unmarshal(data, &legacy); err == nil {
                for i, raw := range legacy.Hosts {
                        var strv string
                        if json.Unmarshal(raw, &strv) == nil && i < len(st.Hosts) && st.Hosts[i].IP == "" {
                                g, ip := splitLegacyHost(strv)
                                st.Hosts[i] = HostEntry{IP: ip, Group: g}
                        }
                }
        }
        s.State = st
}

func splitLegacyHost(s string) (group, ip string) {
        for i := 0; i < len(s); i++ {
                if s[i] == ':' {
                        // group part must not look like ipv6
                        return s[:i], s[i+1:]
                }
        }
        return "Общие", s
}

// Save persists state atomically. Passwords are encrypted on disk;
// при включённом мастер-пароле шифруется весь файл.
func (s *StateStore) Save() error {
        s.mu.Lock()
        defer s.mu.Unlock()
        st := s.State // shallow copy
        // ensure secrets are encrypted (machine-key mode; при мастер-шифровании
        // это не нужно — но не мешает).
        // v1.18.0: если расшифровка не удалась (ключ машины потерян) — НЕ трогаем
        // поле: шифротекст остаётся на диске, ничего не стирается. Пустое значение
        // после сбоя decMust не перезаписывает шифротекст нулём.
        if v := decMust(st.Password); v != "" {
                if e, err := encryptString(v); err == nil && e != "" {
                        st.Password = e
                }
        }
        if v := decMust(st.RootPass); v != "" {
                if e, err := encryptString(v); err == nil && e != "" {
                        st.RootPass = e
                }
        }
        if v := decMust(st.KeyPass); v != "" {
                if e, err := encryptString(v); err == nil && e != "" {
                        st.KeyPass = e
                }
        }
        if v := decMust(st.Settings.EmailPass); v != "" {
                if e, err := encryptString(v); err == nil && e != "" {
                        st.Settings.EmailPass = e
                }
        }
        // v1.24.0: пароли веб-панелей — те же гарантии: при сбое расшифровки
        // шифротекст не перезаписывается пустотой.
        for k, v := range st.PanelPasses {
                if v := decMust(v); v != "" {
                        if e, err := encryptString(v); err == nil && e != "" {
                                st.PanelPasses[k] = e
                        }
                }
        }
        data, err := json.MarshalIndent(&st, "", "  ")
        if err != nil {
                return err
        }
        if masterActive() != "" {
                data, err = masterSeal(data, masterActive())
                if err != nil {
                        return fmt.Errorf("master seal: %w", err)
                }
        }
        tmp := s.path + ".tmp"
        if err := os.WriteFile(tmp, data, 0600); err != nil {
                return err
        }
        return os.Rename(tmp, s.path)
}

// decFailedWarn — предупреждение в журнал выводится один раз за сеанс.
var decFailedWarn sync.Once

func decMust(v string) string {
        if v == "" {
                return ""
        }
        p, err := decryptString(v)
        if err != nil {
                // v1.18.0 (жалоба: «AUTH: сервер отклонил логин/пароль, хотя всё
                // указано»): при сбое расшифровки — secret.key пересоздан, конфиг
                // перенесён на другую машину, значение повреждено — раньше
                // возвращался сам шифротекст («enc:v1:…»), который подставлялся в
                // поле пароля и уходил на SMTP-сервер как пароль. Теперь сбойный
                // пароль возвращает пустоту и предупреждает пользователя.
                decFailedWarn.Do(func() {
                        logf("warn", "🔐 Сохранённый пароль не расшифрован (ключ этой машины не подходит или значение повреждено). Введите пароли заново: Настройки → SMTP, пароль SSH/root.")
                })
                return ""
        }
        return p
}

// decrypted accessors (v1.20.0: чтение под замком)
func (s *StateStore) Password() string {
        s.mu.RLock()
        v := s.State.Password
        s.mu.RUnlock()
        return decMust(v)
}
func (s *StateStore) RootPassword() string {
        s.mu.RLock()
        v := s.State.RootPass
        s.mu.RUnlock()
        return decMust(v)
}
func (s *StateStore) KeyPassphrase() string {
        s.mu.RLock()
        v := s.State.KeyPass
        s.mu.RUnlock()
        return decMust(v)
}
func (s *StateStore) EmailPass() string {
        s.mu.RLock()
        v := s.State.Settings.EmailPass
        s.mu.RUnlock()
        return decMust(v)
}

// encryptOrWarn — общая логика Set-паролей: при ошибке шифрования
// plaintext НЕ сохраняется (раньше молча писался в state.json), вместо
// этого значение отбрасывается с явным предупреждением в журнал.
func encryptOrWarn(field string, v string) string {
        enc, err := encryptString(v)
        if err != nil {
                logf("fail", "🔐 %s не сохранён: не удалось зашифровать (%v). Введите значение заново.", field, err)
                return ""
        }
        return enc
}

func (s *StateStore) SetPassword(v string) {
        s.mu.Lock()
        defer s.mu.Unlock()
        if v == "" {
                s.State.Password = ""
                return
        }
        s.State.Password = encryptOrWarn("SSH-пароль", v)
}
func (s *StateStore) SetRootPassword(v string) {
        s.mu.Lock()
        defer s.mu.Unlock()
        if v == "" {
                s.State.RootPass = ""
                return
        }
        s.State.RootPass = encryptOrWarn("пароль root", v)
}
func (s *StateStore) SetKeyPassphrase(v string) {
        s.mu.Lock()
        defer s.mu.Unlock()
        if v == "" {
                s.State.KeyPass = ""
                return
        }
        s.State.KeyPass = encryptOrWarn("пароль ключа", v)
}

// PanelPass — расшифрованный пароль веб-панели (v1.24.0).
func (s *StateStore) PanelPass(id string) string {
        s.mu.RLock()
        v := s.State.PanelPasses[id]
        s.mu.RUnlock()
        return decMust(v)
}

// SetPanelPass — сохранить пароль веб-панели (шифруется AES-256-GCM).
func (s *StateStore) SetPanelPass(id, v string) {
        s.mu.Lock()
        defer s.mu.Unlock()
        if s.State.PanelPasses == nil {
                s.State.PanelPasses = map[string]string{}
        }
        if v == "" {
                delete(s.State.PanelPasses, id)
                return
        }
        s.State.PanelPasses[id] = encryptOrWarn("пароль веб-панели", v)
}

// saveWebPanels — записать список веб-панелей в state.json.
func saveWebPanels() error {
        return store.Save()
}

func (s *StateStore) SetEmailPass(v string) {
        s.mu.Lock()
        defer s.mu.Unlock()
        if v == "" {
                s.State.Settings.EmailPass = ""
                return
        }
        s.State.Settings.EmailPass = encryptOrWarn("пароль SMTP", v)
}

// ---------- hosts helpers ----------

// findHostLocked — поиск хоста БЕЗ захвата замка (внутренний хелпер).
func (s *StateStore) findHostLocked(ip string) *HostEntry {
        for i := range s.State.Hosts {
                if s.State.Hosts[i].IP == ip {
                        return &s.State.Hosts[i]
                }
        }
        return nil
}

func (s *StateStore) FindHost(ip string) *HostEntry {
        s.mu.RLock()
        defer s.mu.RUnlock()
        return s.findHostLocked(ip)
}

func (s *StateStore) SetHostStatus(ip, status string) {
        s.mu.Lock()
        defer s.mu.Unlock()
        if h := s.findHostLocked(ip); h != nil {
                h.Status = status
        }
}

func (s *StateStore) RemoveHosts(ips []string) {
        s.mu.Lock()
        defer s.mu.Unlock()
        // v1.20.0: новый слайс вместо in-place фильтра [:0] — общий backing
        // array портил shallow copy в Save и давал гонку с читателями.
        out := make([]HostEntry, 0, len(s.State.Hosts))
        for _, h := range s.State.Hosts {
                drop := false
                for _, ip := range ips {
                        if h.IP == ip {
                                drop = true
                                break
                        }
                }
                if !drop {
                        out = append(out, h)
                }
        }
        s.State.Hosts = out
}

func (s *StateStore) AddHost(ip, group string) error {
        return s.AddHostNamed(ip, "", group)
}

// AddHostNamed добавляет хост с пользовательским именем.
func (s *StateStore) AddHostNamed(ip, name, group string) error {
        if ip == "" {
                return errors.New("пустой адрес")
        }
        s.mu.Lock()
        defer s.mu.Unlock() // v1.14.0: метод мог зваться из фоновых горутин (импорт, восстановление)
        // v1.20.0: findHostLocked — RWMutex НЕ реентерабелен, вызов s.FindHost
        // (RLock) под удерживаемым Lock давал самоблокировку
        if s.findHostLocked(ip) != nil {
                return fmt.Errorf("хост %s уже есть", ip)
        }
        if group == "" {
                group = "Общие"
        }
        s.State.Hosts = append(s.State.Hosts, HostEntry{IP: ip, Name: strings.TrimSpace(name), Group: group})
        return nil
}

// UpdateHost меняет адрес/имя/группу существующего хоста.
// Возвращает ошибку, если новый адрес занят другим хостом.
func (s *StateStore) UpdateHost(oldIP, newIP, newName, newGroup string) error {
        s.mu.Lock()
        defer s.mu.Unlock()
        newIP = strings.TrimSpace(newIP)
        if newIP == "" {
                return errors.New("пустой адрес")
        }
        h := s.findHostLocked(oldIP)
        if h == nil {
                return fmt.Errorf("хост %s не найден", oldIP)
        }
        if newIP != oldIP {
                if other := s.findHostLocked(newIP); other != nil && other != h {
                        return fmt.Errorf("хост %s уже есть в списке", newIP)
                }
        }
        h.IP = newIP
        h.Name = strings.TrimSpace(newName)
        if newGroup != "" {
                h.Group = newGroup
        }
        return nil
}

// RenameGroup переименовывает группу у всех хостов и в списке групп.
func (s *StateStore) RenameGroup(oldName, newName string) error {
        s.mu.Lock()
        defer s.mu.Unlock()
        newName = strings.TrimSpace(newName)
        if oldName == "" || oldName == "Общие" || oldName == "Все хосты" {
                return errors.New("эту группу переименовать нельзя")
        }
        if newName == "" {
                return errors.New("пустое имя группы")
        }
        if newName == oldName {
                return nil
        }
        for _, g := range s.groupsLocked() {
                if g == newName {
                        return fmt.Errorf("группа «%s» уже есть", newName)
                }
        }
        for i := range s.State.Hosts {
                if s.State.Hosts[i].Group == oldName {
                        s.State.Hosts[i].Group = newName
                }
        }
        for i, g := range s.State.Groups {
                if g == oldName {
                        s.State.Groups[i] = newName
                }
        }
        return nil
}

// Groups returns the union of groups currently used by hosts and the
// groups explicitly created by the user ("Новая группа"), so an empty
// group stays visible in the sidebar until deleted.
// groupsLocked — внутренний хелпер Groups без захвата замка.
func (s *StateStore) groupsLocked() []string {
        seen := map[string]bool{}
        var out []string
        add := func(g string) {
                g = strings.TrimSpace(g)
                if g == "" || g == "Все хосты" || seen[g] {
                        return
                }
                seen[g] = true
                out = append(out, g)
        }
        // persistent (user-created) groups first, in saved order
        for _, g := range s.State.Groups {
                add(g)
        }
        for _, h := range s.State.Hosts {
                add(h.Group)
        }
        return out
}

func (s *StateStore) Groups() []string {
        s.mu.RLock()
        defer s.mu.RUnlock()
        return s.groupsLocked()
}

// AddGroup registers a user-created group; the group immediately appears
// in the sidebar even before any host is placed into it.
func (s *StateStore) AddGroup(name string) error {
        s.mu.Lock()
        defer s.mu.Unlock()
        name = strings.TrimSpace(name)
        if name == "" {
                return errors.New("пустое имя группы")
        }
        if name == "Все хосты" {
                return errors.New("имя зарезервировано")
        }
        for _, g := range s.groupsLocked() {
                if g == name {
                        return fmt.Errorf("группа «%s» уже есть", name)
                }
        }
        s.State.Groups = append(s.State.Groups, name)
        return nil
}

// RemoveGroup drops the persistent marker of a group (hosts are moved out
// separately). Returns false when the group was not user-created.
func (s *StateStore) RemoveGroup(name string) bool {
        s.mu.Lock()
        defer s.mu.Unlock()
        out := make([]string, 0, len(s.State.Groups))
        found := false
        for _, g := range s.State.Groups {
                if g == name {
                        found = true
                        continue
                }
                out = append(out, g)
        }
        s.State.Groups = out
        return found
}

func (s *StateStore) GroupCounts() map[string]int {
        s.mu.RLock()
        defer s.mu.RUnlock()
        m := map[string]int{}
        for _, h := range s.State.Hosts {
                m[h.Group]++
        }
        return m
}

func (s *StateStore) AddReport(e ReportEntry) {
        // v1.14.0: запись велась из горутин каждого хоста без блокировки —
        // при многих хостах одновременные append к слайсу = гонка данных
        // и падение «fatal error: concurrent map writes»/порча памяти.
        s.mu.Lock()
        defer s.mu.Unlock()
        s.State.Reports = append(s.State.Reports, e)
        if len(s.State.Reports) > 5000 {
                s.State.Reports = s.State.Reports[len(s.State.Reports)-5000:]
        }
}

// SetLastOutput потокобезопасно сохраняет последний вывод по хосту
// (v1.14.0: раньше — прямая запись в карту из горутин, гонка).
func (s *StateStore) SetLastOutput(ip, out string) {
        s.mu.Lock()
        defer s.mu.Unlock()
        if s.State.LastOutput == nil {
                s.State.LastOutput = map[string]string{}
        }
        s.State.LastOutput[ip] = out
}

// GetLastOutput — потокобезопасное чтение последнего вывода по хосту.
func (s *StateStore) GetLastOutput(ip string) (string, bool) {
        s.mu.Lock()
        defer s.mu.Unlock()
        v, ok := s.State.LastOutput[ip]
        return v, ok
}

func (s *StateStore) TemplateByName(name string) *Template {
        s.mu.RLock()
        defer s.mu.RUnlock()
        for i := range s.State.Templates {
                if s.State.Templates[i].Name == name {
                        return &s.State.Templates[i]
                }
        }
        return nil
}

func (s *StateStore) ChainByName(name string) *Chain {
        s.mu.RLock()
        defer s.mu.RUnlock()
        for i := range s.State.Chains {
                if s.State.Chains[i].Name == name {
                        return &s.State.Chains[i]
                }
        }
        return nil
}

// ---------- schedules helpers ----------

func (s *StateStore) ScheduleByName(name string) *Schedule {
        s.mu.RLock()
        defer s.mu.RUnlock()
        for i := range s.State.Schedules {
                if s.State.Schedules[i].Name == name {
                        return &s.State.Schedules[i]
                }
        }
        return nil
}

// SchedulesSnapshot — КОПИЯ списка расписаний под замком (v1.20.0):
// планировщик работает с копией, не держа указатели в общий слайс.
func (s *StateStore) SchedulesSnapshot() []Schedule {
        s.mu.RLock()
        defer s.mu.RUnlock()
        out := make([]Schedule, len(s.State.Schedules))
        copy(out, s.State.Schedules)
        return out
}

// SetScheduleLastRun записывает время последнего запуска расписания
// (потокобезопасно; возвращает false, если расписание уже удалено).
func (s *StateStore) SetScheduleLastRun(name, stamp string) bool {
        s.mu.Lock()
        defer s.mu.Unlock()
        for i := range s.State.Schedules {
                if s.State.Schedules[i].Name == name {
                        s.State.Schedules[i].LastRun = stamp
                        return true
                }
        }
        return false
}

func (s *StateStore) RemoveSchedule(name string) {
        s.mu.Lock()
        defer s.mu.Unlock()
        out := make([]Schedule, 0, len(s.State.Schedules))
        for _, sc := range s.State.Schedules {
                if sc.Name != name {
                        out = append(out, sc)
                }
        }
        s.State.Schedules = out
}

// ---------- tags & favorites helpers ----------

// ---------- playbook variables & targets (v1.7.0) ----------

// expandVars подставляет переменные вида {{ имя }} в строку с учётом
// переменных конкретного хоста (они перекрывают глобальные) и встроенных
// значений: {{ hostname }}, {{ ip }}, {{ user }}, {{ date }}, {{ time }}.
func (s *StateStore) expandVars(ip, text string) string {
        if !strings.Contains(text, "{{") {
                return text
        }
        s.mu.RLock()
        hv := map[string]string{}
        if s.State.PlaybookHostVars != nil {
                if m, ok := s.State.PlaybookHostVars[ip]; ok {
                        hv = m
                }
        }
        user := s.State.Username
        hostName, hostGroup := "", ""
        if h := s.findHostLocked(ip); h != nil {
                // значения копируем ПОД замком — указатель в слайс после RUnlock не используем
                hostName = h.DisplayName()
                hostGroup = h.Group
        }
        globals := map[string]string{}
        if s.State.PlaybookVars != nil {
                for k, v := range s.State.PlaybookVars {
                        globals[k] = v
                }
        }
        s.mu.RUnlock()
        builtins := map[string]string{
                "ip":       ip,
                "hostname": ip,
                "user":     user,
                "date":     time.Now().Format("2006-01-02"),
                "time":     time.Now().Format("15:04:05"),
                "datetime": time.Now().Format("2006-01-02 15:04:05"),
        }
        if hostName != "" {
                builtins["hostname"] = hostName
        }
        if hostGroup != "" {
                builtins["group"] = hostGroup
        }
        out := varRe.ReplaceAllStringFunc(text, func(m string) string {
                name := strings.Trim(m, "{} \t")
                if strings.HasPrefix(name, "secret:") {
                        return m // секреты раскрываются отдельно — ниже
                }
                if v, ok := hv[name]; ok {
                        return v
                }
                if v, ok := builtins[name]; ok {
                        return v
                }
                if v, ok := globals[name]; ok {
                        return v
                }
                return m // неизвестная переменная остаётся как есть
        })
        // {{ secret:имя }} — подстановка значений из менеджера секретов (v1.8.0)
        return s.expandSecretRefs(ip, out)
}

var varRe = regexp.MustCompile(`\{\{\s*[^{}\s]+\s*\}\}`)

// varExists — объявлена ли переменная (глобальная, хостовая или встроенная);
// используется проверкой «Проверить перед запуском» (v1.9.0).
func (s *StateStore) varExists(name string) bool {
        if strings.HasPrefix(name, "secret:") {
                // SecretValue берёт свой замок — захватывать s.mu здесь не нужно
                return s.SecretValue(strings.TrimPrefix(name, "secret:")) != ""
        }
        s.mu.RLock()
        defer s.mu.RUnlock()
        switch name {
        case "ip", "hostname", "user", "date", "time", "datetime", "group":
                return true
        }
        if s.State.PlaybookVars != nil {
                if _, ok := s.State.PlaybookVars[name]; ok {
                        return true
                }
        }
        for _, m := range s.State.PlaybookHostVars {
                if _, ok := m[name]; ok {
                        return true
                }
        }
        return false
}

// expandTaskVars раскрывает переменные во всех текстовых полях задачи.
func (s *StateStore) expandTaskVars(ip string, t PlaybookTask) PlaybookTask {
        t.Source = s.expandVars(ip, t.Source)
        t.Action = s.expandVars(ip, t.Action)
        t.Dest = s.expandVars(ip, t.Dest)
        t.Search = s.expandVars(ip, t.Search)
        t.Replace = s.expandVars(ip, t.Replace)
        t.RestartService = s.expandVars(ip, t.RestartService)
        if len(t.PostCommands) > 0 {
                pc := make([]string, len(t.PostCommands))
                for i, c := range t.PostCommands {
                        pc[i] = s.expandVars(ip, c)
                }
                t.PostCommands = pc
        }
        return t
}

// ToggleFav переключает звёздочку у хоста.
func (s *StateStore) ToggleFav(ip string) bool {
        s.mu.Lock()
        defer s.mu.Unlock()
        h := s.findHostLocked(ip)
        if h == nil {
                return false
        }
        h.Fav = !h.Fav
        return h.Fav
}

// SetTags заменяет список меток хоста.
func (s *StateStore) SetTags(ip string, tags []string) {
        s.mu.Lock()
        defer s.mu.Unlock()
        h := s.findHostLocked(ip)
        if h == nil {
                return
        }
        h.Tags = tags
}

// AllTags — все используемые метки (для подсказок).
func (s *StateStore) AllTags() []string {
        s.mu.RLock()
        defer s.mu.RUnlock()
        seen := map[string]bool{}
        var out []string
        for _, h := range s.State.Hosts {
                for _, t := range h.Tags {
                        t = strings.TrimSpace(t)
                        if t != "" && !seen[t] {
                                seen[t] = true
                                out = append(out, t)
                        }
                }
        }
        return out
}

// jsonMarshal обёртка для masterpass.go.
func jsonMarshal(v interface{}) ([]byte, error) {
        return json.MarshalIndent(v, "", "  ")
}
