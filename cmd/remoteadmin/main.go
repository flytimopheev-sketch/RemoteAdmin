package main

import (
        "fmt"
        "os"
        "os/exec"
        "path/filepath"
        "strings"
        "syscall"

        "github.com/gotk3/gotk3/gtk"
        "golang.org/x/sys/unix"
)

// global run flags (v1.21.0: перенесены из локальных переменных main() —
// нужны maybeSpawnKeepAlive, чтобы не запускать фоновый процесс при
// selftest/autotest/снятии скриншотов)
var (
        selftest    = false
        autotest    = false
        daemon      = false
        apiDaemon   = false
        shotDir     = ""
        shotDialogs = ""
)

// main.go — точки входа: GUI, --scheduler-daemon (расписания без GUI),
// --api-daemon (только REST API/localhost без расписаний, v1.21.0),
// --selftest/--autotest для проверки под Xvfb.

// instanceLockFile держится открытым до конца процесса: flock отпускается
// автоматически при завершении (в т.ч. при падении).
var instanceLockFile *os.File

// acquireInstanceLock — защита от двойного запуска (v1.20.0): одновременный
// запуск GUI и --scheduler-daemon давал ДВОЙНОЕ выполнение расписаний и
// last-writer-wins по state.json.
func acquireInstanceLock() error {
        dir, err := configDir()
        if err != nil {
                return err
        }
        // каталог может ещё не существовать (замок берётся до initStateStore)
        if err := os.MkdirAll(dir, 0700); err != nil {
                return err
        }
        lf, err := os.OpenFile(filepath.Join(dir, "instance.lock"), os.O_CREATE|os.O_RDWR, 0600)
        if err != nil {
                return err
        }
        if err := unix.Flock(int(lf.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
                lf.Close()
                return fmt.Errorf("другой экземпляр RemoteAdmin уже запущен (GUI или --scheduler-daemon); одновременная работа двух экземпляров недопустима — расписания выполнялись бы дважды")
        }
        instanceLockFile = lf
        return nil
}

// releaseInstanceLock — явно отпустить flock (v1.21.0): перед запуском
// фонового localhost-процесса при закрытии окна, чтобы он смог взять замок
// сам (его процесс стартует ещё до завершения нашего).
func releaseInstanceLock() {
        if instanceLockFile != nil {
                _ = instanceLockFile.Close()
                instanceLockFile = nil
        }
}

// spawnKeepAliveDaemon — запустить detached-процесс --api-daemon (v1.21.0).
// Вызывается при закрытии окна, если включено «Держать localhost работающим
// после закрытия окна» и REST API включён. Расписания этот режим не
// выполняет — только дашборд и мониторинг.
func spawnKeepAliveDaemon() (pid int, err error) {
        self, err := os.Executable()
        if err != nil {
                return 0, err
        }
        releaseInstanceLock() // демон должен успеть взять замок сам
        cmd := exec.Command(self, "--api-daemon")
        // новый сеанс: процесс переживает закрытие терминала/окна
        cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
        cmd.Stdin = nil
        cmd.Stdout = nil
        cmd.Stderr = nil
        cmd.Env = append(os.Environ(), "RA_KEEP_ALIVE=1")
        if err := cmd.Start(); err != nil {
                return 0, err
        }
        go func() { _ = cmd.Wait() }() // предотвратить зомби
        return cmd.Process.Pid, nil
}

// maybeSpawnKeepAlive — при закрытии окна: если пользователь включил
// «Держать localhost работающим», REST API включён, хранилище не за
// мастер-паролем и это не тестовый запуск — запускаем --api-daemon.
func maybeSpawnKeepAlive() bool {
        if selftest || autotest || shotDir != "" || shotDialogs != "" || daemon {
                return false
        }
        s := store.State.Settings
        if !s.DashKeepAlive || !s.APIEnabled {
                return false
        }
        // мастер-шифрование: фоновый процесс не расшифрует state.json без пароля
        if masterActive() != "" || pendingUnlockActive() {
                logf("warn", "🌐 «localhost после закрытия окна» пропущено: включён мастер-пароль (фоновый процесс не может расшифровать хранилище). Используйте --scheduler-daemon с RA_MASTER_PASS")
                return false
        }
        pid, err := spawnKeepAliveDaemon()
        if err != nil {
                logf("warn", "🌐 Не удалось запустить фоновый localhost-режим: %v", err)
                return false
        }
        logf("ok", "🌐 localhost продолжает работать в фоне (PID %d): http://127.0.0.1:%d/ — остановится автоматически при следующем запуске программы", pid, s.APIPort)
        return true
}

func main() {
        // CLI args
        for _, a := range os.Args[1:] {
                switch a {
                case "--version", "-v":
                        fmt.Printf("%s %s\n", AppName, AppVersion)
                        return
                case "--help", "-h":
                        fmt.Printf("%s %s — SSH-менеджер группы хостов\n", AppName, AppVersion)
                        fmt.Println("  --selftest   запустить самопроверку интерфейса (headless)")
                        fmt.Println("  --scheduler-daemon  фоновый планировщик без GUI (cron работает при закрытом окне)")
                        fmt.Println("  --api-daemon        фоновый localhost: REST API и мониторинг без расписаний (v1.21.0)")
                        fmt.Println("  --version    показать версию")
                        return
                }
        }

        selftest = false
        autotest = false
        daemon = false
        shotDir = ""
        shotDialogs = ""
        for _, a := range os.Args[1:] {
                if a == "--selftest" {
                        selftest = true
                }
                if a == "--autotest" {
                        autotest = true
                }
                if a == "--scheduler-daemon" {
                        daemon = true
                }
                if a == "--api-daemon" {
                        apiDaemon = true
                }
                if strings.HasPrefix(a, "--shot=") {
                        shotDir = strings.TrimPrefix(a, "--shot=")
                }
                if strings.HasPrefix(a, "--shot-dialogs=") {
                        shotDialogs = strings.TrimPrefix(a, "--shot-dialogs=")
                }
        }

        if err := acquireInstanceLock(); err != nil {
                // v1.21.0: если замок держит наш фоновый localhost-режим — корректно
                // забираем работу у него (раньше пользователь просто получал отказ
                // «другой экземпляр уже запущен» и не мог открыть программу)
                if apiDaemon || daemon {
                        fmt.Fprintln(os.Stderr, "запуск:", err)
                        os.Exit(1)
                }
                if stopDaemonIfRunning() {
                        if err2 := acquireInstanceLock(); err2 != nil {
                                fmt.Fprintln(os.Stderr, "запуск:", err2)
                                os.Exit(1)
                        }
                } else {
                        fmt.Fprintln(os.Stderr, "запуск:", err)
                        os.Exit(1)
                }
        }
        if err := initStateStore(); err != nil {
                fmt.Fprintln(os.Stderr, "state:", err)
                os.Exit(1)
        }
        auditInit()
        // v1.26.0 (Этап 8): SQLite-хранилище — аудит, метрики, снимки
        // инвентаризации; миграция audit.jsonl выполняется один раз
        storageInit()
        initKnownHosts()
        // v1.21.0: вторая волна стартовых плагинов (один раз; удалённые
        // пользователем плагины не навязываются повторно)
        seedOnce.Do(ensureSeedPluginsV2)

        // v1.13.0: фоновый планировщик — работает без GUI, пока окно закрыто
        // (ответ на вопрос «если программу закрыть, планировщик не будет
        // работать?»). См. runSchedulerDaemon в scheduler.go.
        if daemon {
                runSchedulerDaemon()
                return
        }
        // v1.21.0: фоновый «только localhost» — REST API и мониторинг без
        // расписаний. Автоматически запускается при закрытии окна, если
        // включено в Настройках → REST API и localhost.
        if apiDaemon {
                runAPIDaemon()
                return
        }

        // RA_DEMO_SSH=1 — встроенный демо-хост (принимает любые логин/пароль):
        // позволяет попробовать SSH/SFTP без реального сервера.
        if os.Getenv("RA_DEMO_SSH") == "1" {
                var srv *fakeSSHServer
                var err error
                for _, p := range []int{2222, 2223, 2224, 2225} {
                        srv, err = startFakeSSHServerOn(fmt.Sprintf("127.0.0.1:%d", p), "*", "")
                        if err == nil {
                                break
                        }
                }
                if srv != nil {
                        demoHost := fmt.Sprintf("127.0.0.1:%d", srv.port)
                        if store.FindHost(demoHost) == nil {
                                _ = store.AddHost(demoHost, "Демо")
                        }
                        fmt.Println("demo ssh host:", demoHost)
                }
        }

        gtk.Init(nil)
        if err := buildApp(selftest); err != nil {
                fmt.Fprintln(os.Stderr, "ui:", err)
                os.Exit(1)
        }

        // хранилище зашифровано мастер-паролем — спросить его сразу после
        // появления окна (до первого обращения к данным в UI)
        if pendingUnlock {
                glibIdle(func() {
                        if !unlockDialog() {
                                appQuit()
                                return
                        }
                        // данные загрузились — обновить все вкладки
                        app.refreshAfterUnlock()
                        startScheduler()
                })
        } else {
                startScheduler()
        }
        // v1.16.0: REST API (если включён в настройках) — мониторинг и журнал
        // открываются браузером на http://127.0.0.1:8087/
        startRestAPI()

        if selftest {
                logf("ok", "Selftest: интерфейс собран, хостов в state: %d", len(store.State.Hosts))
                fmt.Println("SELFTEST OK")
        }
        if shotDir != "" {
                _ = os.MkdirAll(shotDir, 0755)
                glibIdle(func() { app.captureSeq(shotDir, 0) })
        }
        if shotDialogs != "" {
                _ = os.MkdirAll(shotDialogs, 0755)
                glibIdle(func() { captureDialogs(shotDialogs) })
        }
        if autotest {
                runAutotest()
        }
        gtk.Main()

        if err := store.Save(); err != nil {
                fmt.Fprintln(os.Stderr, "save:", err)
        }
        // v1.21.0: окно закрыто — если включено «Держать localhost работающим
        // после закрытия окна», остаёмся доступными в браузере (фоновый
        // процесс продолжает отдавать дашборд и мониторинг)
        maybeSpawnKeepAlive()
        if autotest && atFailures > 0 {
                os.Exit(1)
        }
}
