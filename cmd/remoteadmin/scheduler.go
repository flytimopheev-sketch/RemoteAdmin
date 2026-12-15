package main

import (
        "errors"
        "fmt"
        "os"
        "os/signal"
        "path/filepath"
        "sort"
        "strconv"
        "strings"
        "syscall"
        "time"
)

// ---------- планировщик задач (cron внутри приложения) ----------
//
// Каждое расписание = шаблон задач + группа хостов + cron-выражение.
// Галка каждые 20 секунд проверяет: пора ли запускать? Если да — шаблон
// выполняется на хостах группы через обычный движок плейбуков (с отчётом
// в журнал, уведомлениями и webhook'ом).

type Schedule struct {
        Name     string `json:"name"`
        Template string `json:"template"` // имя шаблона из библиотеки
        Group    string `json:"group"`    // группа хостов или «Все хосты»
        Cron     string `json:"cron"`     // "*/15 * * * *" (5 полей)
        Enabled  bool   `json:"enabled"`
        LastRun  string `json:"last_run,omitempty"`
}

// ---------- парсер cron ----------

type cronField struct {
        min, max int
}

var cronFields = []cronField{
        {0, 59}, // минута
        {0, 23}, // час
        {1, 31}, // день месяца
        {1, 12}, // месяц
        {0, 6},  // день недели (0=вс, как в cron)
}

const cronWeekdaysRu = "пн вт ср чт пт сб вс"

// parseCron разбирает 5-поле cron. Возвращает 5 наборов допустимых значений.
func parseCron(expr string) ([][]int, error) {
        fields := strings.Fields(strings.TrimSpace(expr))
        if len(fields) != 5 {
                return nil, fmt.Errorf("нужно 5 полей (мин час день мес день_недели), получено %d", len(fields))
        }
        out := make([][]int, 5)
        for i, f := range fields {
                vals, err := cronParseField(f, cronFields[i].min, cronFields[i].max, i == 4)
                if err != nil {
                        return nil, fmt.Errorf("поле %d («%s»): %v", i+1, f, err)
                }
                if len(vals) == 0 {
                        return nil, fmt.Errorf("поле %d («%s») не даёт ни одного значения", i+1, f)
                }
                out[i] = vals
        }
        return out, nil
}

func cronParseField(f string, min, max int, dow bool) ([]int, error) {
        var set []int
        for _, part := range strings.Split(f, ",") {
                part = strings.TrimSpace(part)
                if part == "" {
                        return nil, errors.New("пустой элемент списка")
                }
                // имена дней недели пн/вт/...
                if dow {
                        for i, name := range strings.Fields(cronWeekdaysRu) {
                                if strings.EqualFold(part, name) || strings.EqualFold(part, name+"-"+name) {
                                        part = strconv.Itoa((i + 1) % 7)
                                }
                        }
                }
                step := 1
                range_ := part
                if i := strings.Index(part, "/"); i >= 0 {
                        range_ = part[:i]
                        s, err := strconv.Atoi(part[i+1:])
                        if err != nil || s <= 0 {
                                return nil, errors.New("неверный шаг")
                        }
                        step = s
                }
                lo, hi := min, max
                switch {
                case range_ == "*" || range_ == "?":
                        // весь диапазон
                case step == 1 && !strings.Contains(range_, "-"):
                        // одиночное значение: ровно оно («3» для часов = 03:00, не 3..23)
                        v, e := cronNum(range_, min, max)
                        if e != nil {
                                return nil, e
                        }
                        lo, hi = v, v
                default:
                        var e error
                        lo, hi, e = cronRange(range_, min, max)
                        if e != nil {
                                return nil, e
                        }
                }
                if lo > hi {
                        return nil, fmt.Errorf("начало %d больше конца %d", lo, hi)
                }
                for v := lo; v <= hi; v += step {
                        set = append(set, v)
                }
        }
        sort.Ints(set)
        // dedup
        var out []int
        for i, v := range set {
                if i == 0 || v != set[i-1] {
                        out = append(out, v)
                }
        }
        return out, nil
}

func cronRange(s string, min, max int) (int, int, error) {
        parts := strings.SplitN(s, "-", 2)
        if len(parts) == 2 {
                lo, e1 := cronNum(parts[0], min, max)
                hi, e2 := cronNum(parts[1], min, max)
                if e1 != nil || e2 != nil {
                        return 0, 0, errors.New("неверный диапазон")
                }
                return lo, hi, nil
        }
        // одиночное значение: */N → старт от min; N/N → от N
        v, err := cronNum(s, min, max)
        if err != nil {
                return 0, 0, err
        }
        return v, max, nil
}

func cronNum(s string, min, max int) (int, error) {
        v, err := strconv.Atoi(strings.TrimSpace(s))
        if err != nil {
                return 0, fmt.Errorf("«%s» не число", s)
        }
        if v < min || v > max {
                return 0, fmt.Errorf("значение %d вне диапазона %d–%d", v, min, max)
        }
        return v, nil
}

// cronNext вычисляет следующий момент запуска строго после from.
func cronNext(expr string, from time.Time) (time.Time, error) {
        f, err := parseCron(expr)
        if err != nil {
                return time.Time{}, err
        }
        t := from.Truncate(time.Minute).Add(time.Minute)
        limit := t.AddDate(0, 0, 366*2)
        for t.Before(limit) {
                if !containsInt(f[3], int(t.Month())) {
                        t = t.AddDate(0, 0, 1)
                        t = time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
                        continue
                }
                if !containsInt(f[4], int(t.Weekday())) || !containsInt(f[2], t.Day()) {
                        t = t.AddDate(0, 0, 1)
                        t = time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
                        continue
                }
                if !containsInt(f[1], t.Hour()) {
                        t = t.Add(time.Hour)
                        t = t.Truncate(time.Hour)
                        continue
                }
                if !containsInt(f[0], t.Minute()) {
                        t = t.Add(time.Minute)
                        continue
                }
                return t, nil
        }
        return time.Time{}, errors.New("не удалось найти время запуска за 2 года")
}

func containsInt(list []int, v int) bool {
        for _, x := range list {
                if x == v {
                        return true
                }
        }
        return false
}

// cronHuman — человекочитаемое описание выражения.
func cronHuman(expr string) string {
        f := strings.Fields(strings.TrimSpace(expr))
        if len(f) != 5 {
                return "неверное выражение"
        }
        var parts []string
        switch {
        case f[0] == "*" && f[1] == "*":
                parts = append(parts, "каждую минуту")
        case strings.HasPrefix(f[0], "*/") && f[1] == "*":
                parts = append(parts, "каждые "+strings.TrimPrefix(f[0], "*/")+" минут")
        case f[1] == "*":
                parts = append(parts, "ежечасно на "+f[0]+"-й минуте")
        default:
                parts = append(parts, fmt.Sprintf("в %s:%s", pad2(f[1]), pad2(f[0])))
        }
        dow := func(s string) string {
                // заменяем 1..7 на имена дней недели, остальное оставляем как есть
                fields := strings.Split(s, ",")
                var out []string
                for _, fld := range fields {
                        known := map[string]string{"0": "вс", "1": "пн", "2": "вт", "3": "ср", "4": "чт", "5": "пт", "6": "сб", "7": "вс"}
                        if nm, ok := known[fld]; ok {
                                out = append(out, nm)
                        } else {
                                out = append(out, fld)
                        }
                }
                return strings.Join(out, ",")
        }
        if f[2] != "*" && f[4] != "*" {
                parts = append(parts, fmt.Sprintf("в %s-е числа месяца и по дням (%s)", f[2], dow(f[4])))
        } else if f[2] != "*" {
                parts = append(parts, fmt.Sprintf("в %s-е числа месяца", f[2]))
        } else if f[4] != "*" {
                parts = append(parts, fmt.Sprintf("по дням недели (%s)", dow(f[4])))
        }
        return strings.Join(parts, ", ")
}

func pad2(s string) string {
        v := atoiSafe(s)
        return fmt.Sprintf("%02d", v)
}

// ---------- движок расписаний ----------

// daemonMode — работа без GUI (--scheduler-daemon): расписание выполняется
// в фоне, GTK не инициализируется, logf печатает в stdout, все обращения
// к интерфейсу пропускаются (см. runParallel, schedulerTick).
var daemonMode = false

// scheduleDue проверяет: пора ли запускать (последний запуск был до
// вычисленного предыдущего срабатывания).
//
// v1.20.0: раньше задача запускалась ДО момента расписания — «next <= now+21с»
// запускал задание на 03:00 уже в 02:59:39. Теперь считается ПРЕДЫДУЩИЙ
// cron-момент (последний прошедший) и запуск происходит, только если
// LastRun старше него: задание выполняется сразу ПОСЛЕ своего момента
// (задержка — не более одного тика, 20 с), а пропущенные из-за сна/нагрузки
// тики не приводят к молчаливому пропуску — срабатывает catch-up.
func scheduleDue(s Schedule, now time.Time) bool {
        if !s.Enabled {
                return false
        }
        // предыдущий (текущий или только что прошедший) момент срабатывания:
        // cron-моменты кратны минуте, поэтому ищем в окне последних 70 секунд
        prev, err := cronNext(s.Cron, now.Add(-70*time.Second))
        if err != nil {
                return false
        }
        if prev.After(now) {
                return false // момента ещё не было — ждём
        }
        if s.LastRun != "" {
                last, e := time.ParseInLocation("2006-01-02 15:04:05", s.LastRun, time.Local)
                if e == nil && !last.Before(prev) {
                        return false // это срабатывание уже выполнялось
                }
        }
        return true
}

// schedulerTick вызывается по таймеру каждые 20 секунд.
func schedulerTick() {
        now := time.Now()
        changed := false
        // v1.20.0: срез копируется под замком, в горутину уходит КОПИЯ структуры
        // (раньше туда уходил указатель в слайс — гонка с UI-правками расписаний).
        type dueJob struct {
                sched Schedule
                at    time.Time
        }
        var jobs []dueJob
        for _, sc := range store.SchedulesSnapshot() {
                if scheduleDue(sc, now) {
                        jobs = append(jobs, dueJob{sched: sc, at: now})
                }
        }
        for _, j := range jobs {
                stamp := now.Format("2006-01-02 15:04:05")
                if store.SetScheduleLastRun(j.sched.Name, stamp) {
                        changed = true
                }
                js := j // копия для горутины
                goSafe("расписание "+j.sched.Name, func() { runScheduled(js.sched, js.at) })
        }
        if changed {
                if app != nil && app.schedUI != nil {
                        app.schedUI.refresh()
                }
                _ = store.Save()
        }
        // v1.16.0: ежедневная сводка на почту (если включена) — проверка в том
        // же тике; сама сводка шлётся не чаще раза в сутки (LastDigestDate).
        digestCheck()
}

// runSchedulerDaemon — фоновый режим планировщика (v1.13.0).
//
// Вопрос пользователя v1.12.0: «если программу закрыть — планировщик не
// будет работать?» Раньше — да, таймер жил в GUI. Теперь приложение можно
// запустить без окна: `remoteadmin --scheduler-daemon` — процесс висит в
// фоне, проверяет cron каждые 20 секунд, выполняет шаблоны и пишет журнал
// в stdout. Удобно под systemd-юзер-юнитом или в autostart.
//
// Если хранилище зашифровано мастер-паролем, пароль берётся из переменной
// окружения RA_MASTER_PASS либо запрашивается в терминале.
func runSchedulerDaemon() {
        daemonMode = true
        writeDaemonPidFile("scheduler")
        fmt.Printf("%s %s — планировщик работает в фоне (без GUI). Ctrl+C — выход.\n", AppName, AppVersion)
        if pendingUnlockActive() {
                pass := os.Getenv("RA_MASTER_PASS")
                if pass == "" {
                        // v1.20.0: пароль читается без эха в терминале
                        // (RA_MASTER_PASS остаётся для неинтерактивных систем;
                        // в юнит-используйте EnvironmentFile с правами 0600 —
                        // переменные из Environment= видны через systemctl show)
                        pass = readPasswordNoEcho("Хранилище зашифровано — введите мастер-пароль: ")
                }
                if err := tryUnlockStore(pass); err != nil {
                        fmt.Fprintln(os.Stderr, "Не удалось разблокировать хранилище:", err)
                        os.Exit(1)
                }
                fmt.Println("Хранилище разблокировано.")
        }
        // закрытие данных при завершении (SIGINT/SIGTERM)
        go func() {
                c := make(chan os.Signal, 1)
                signal.Notify(c, os.Interrupt, syscall.SIGTERM)
                <-c
                _ = store.Save()
                fmt.Println("\nПланировщик остановлен.")
                os.Exit(0)
        }()
        // v1.16.0: в демоне доступны REST API (браузер) и фоновый мониторинг
        // с почтовыми алертами — «видно, когда программа выключена»: окно
        // закрыто, но мониторинг/журнал остаются по адресу http://127.0.0.1:8087/
        apiMode = "daemon"
        startRestAPI()
        goSafe("демон: мониторинг", runDaemonMonitor)
        for {
                func() {
                        defer crashRecover("tick планировщика (daemon)")
                        schedulerTick()
                }()
                time.Sleep(20 * time.Second)
        }
}

// runAPIDaemon — фоновый режим «только localhost» (v1.21.0): REST API и
// мониторинг работают после закрытия окна программы, но РАСПИСАНИЯ НЕ
// ВЫПОЛНЯЮТСЯ (в отличие от --scheduler-daemon). Запускается автоматически,
// если в настройках включено «Держать localhost работающим после закрытия
// окна»; можно запустить и вручную: remoteadmin --api-daemon.
func runAPIDaemon() {
        daemonMode = true
        writeDaemonPidFile("api")
        fmt.Printf("%s %s — localhost-режим в фоне (REST API и мониторинг; расписания не выполняются). Ctrl+C — выход.\n", AppName, AppVersion)
        if pendingUnlockActive() {
                // keep-alive GUI такой демон не запускает (проверка на его
                // стороне), но при ручном запуске пароль всё равно нужен
                pass := os.Getenv("RA_MASTER_PASS")
                if pass == "" {
                        pass = readPasswordNoEcho("Хранилище зашифровано — введите мастер-пароль: ")
                }
                if err := tryUnlockStore(pass); err != nil {
                        fmt.Fprintln(os.Stderr, "Не удалось разблокировать хранилище:", err)
                        os.Exit(1)
                }
        }
        go func() {
                c := make(chan os.Signal, 1)
                signal.Notify(c, os.Interrupt, syscall.SIGTERM)
                <-c
                _ = store.Save()
                fmt.Println("\nlocalhost-режим остановлен.")
                os.Exit(0)
        }()
        apiMode = "daemon"
        startRestAPI()
        goSafe("localhost-демон: мониторинг", runDaemonMonitor)
        // основной поток живёт вечно (сигнал выше завершает процесс);
        // select{} нельзя — сработал бы детектор дедлока
        for {
                time.Sleep(30 * time.Second)
        }
}

// daemonPidPath — файл с PID фонового процесса (--scheduler-daemon или
// --api-daemon). Нужен GUI, чтобы при повторном запуске корректно забрать
// работу у localhost-демона (иначе второй экземпляр просто отклонялся
// сообщением о занятом lock — и пользователь не мог открыть программу).
func daemonPidPath() string {
        dir, err := configDir()
        if err != nil {
                return ""
        }
        return filepath.Join(dir, "daemon.pid")
}

// writeDaemonPidFile сохраняет PID текущего фонового процесса.
func writeDaemonPidFile(kind string) {
        p := daemonPidPath()
        if p == "" {
                return
        }
        _ = os.WriteFile(p, []byte(fmt.Sprintf("%d %s\n", os.Getpid(), kind)), 0644)
}

// stopDaemonIfRunning останавливает фоновый процесс (по daemon.pid) и ждёт,
// пока он освободит instance-lock. Возвращает true, если демон был и
// остановлен (или pidfile устарел — процесс уже мёртв).
func stopDaemonIfRunning() bool {
        p := daemonPidPath()
        if p == "" {
                return false
        }
        data, err := os.ReadFile(p)
        if err != nil {
                return false
        }
        fields := strings.Fields(string(data))
        if len(fields) == 0 {
                return false
        }
        pid, err := strconv.Atoi(fields[0])
        if err != nil || pid <= 1 || pid == os.Getpid() {
                return false
        }
        // проверяем, что процесс жив и это действительно наш демон
        // (PID мог занять другой процесс после перезагрузки)
        cmdData, cerr := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
        isOurs := cerr == nil && strings.Contains(strings.ReplaceAll(string(cmdData), "\x00", " "), "remoteadmin") &&
                (strings.Contains(string(cmdData), "--scheduler-daemon") || strings.Contains(string(cmdData), "--api-daemon"))
        if !isOurs {
                return false
        }
        fmt.Println("Останавливаю фоновый localhost-режим (PID", pid, ")…")
        _ = syscall.Kill(pid, syscall.SIGTERM)
        // ждём завершения до ~8 с: процесс должен снять instance-lock
        for i := 0; i < 40; i++ {
                if err := syscall.Kill(pid, 0); err != nil {
                        return true // завершился
                }
                time.Sleep(200 * time.Millisecond)
        }
        _ = syscall.Kill(pid, syscall.SIGKILL)
        return true
}

// runScheduled выполняет шаблон на группе хостов.
func runScheduled(s Schedule, when time.Time) {
        tpl := store.TemplateByName(s.Template)
        if tpl == nil {
                logf("fail", "⏰ Расписание «%s»: шаблон «%s» не найден", s.Name, s.Template)
                return
        }
        var ips []string
        for _, h := range store.State.Hosts {
                if s.Group == "Все хосты" || h.Group == s.Group {
                        ips = append(ips, h.IP)
                }
        }
        if len(ips) == 0 {
                logf("warn", "⏰ Расписание «%s»: в группе «%s» нет хостов", s.Name, s.Group)
                return
        }
        if store.State.Username == "" || (store.Password() == "" && store.State.KeyPath == "") {
                logf("fail", "⏰ Расписание «%s»: не заданы доступы SSH (логин/пароль)", s.Name)
                return
        }
        logf("accent", "⏰ Расписание «%s» запускает «%s» на %d хост(ов) [%s]", s.Name, s.Template, len(ips), s.Cron)
        runPlaybookOnHosts(ips, tpl.Tasks, "⏰ "+s.Name+": "+s.Template)
}

// nextRunText — строка «следующий запуск» для таблицы.
func nextRunText(s Schedule) string {
        if !s.Enabled {
                return "— (выключено)"
        }
        t, err := cronNext(s.Cron, time.Now())
        if err != nil {
                return "ошибка: " + err.Error()
        }
        return t.Format("02.01 15:04")
}

// startScheduler — таймер на 20 с (glibTimeout принимает МИЛЛИСЕКУНДЫ;
// раньше было 20 — планировщик тикал 50 раз в секунду и каждый тик парсил
// cron всех расписаний, нагружая CPU).
func startScheduler() {
        glibTimeout(20000, func() bool {
                defer func() {
                        if r := recover(); r != nil {
                                logf("fail", "scheduler panic: %v", r)
                        }
                }()
                schedulerTick()
                return true
        })
}
