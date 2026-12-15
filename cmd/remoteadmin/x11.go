package main

// x11.go — нативный SSH X11-форвардинг (v1.21.0, кнопка «Принтеры»).
//
// Раньше настройка принтеров на удалённом хосте требовала цепочки ручных
// шагов: ssh -Y admin@хост → «yes» на ключ хоста → su с паролем →
// system-config-printer. Кнопка «Принтеры» делает всё это одним нажатием:
//
//  1. программа подключается по SSH сохранёнными доступами (ключ хоста —
//     через общий механизм known_hosts с TOFU-подтверждением);
//  2. на сессии запрашивается X11-форвардинг ("x11-req" — как ssh -Y);
//  3. каналы "x11", которые открывает sshd, мостом пробрасываются на
//     ЛОКАЛЬНЫЙ дисплей (unix-сокет /tmp/.X11-unix/XN, фолбэк — TCP
//     127.0.0.1:6000+N);
//  4. выполняется system-config-printer (при включённом root-режиме —
//     через su с паролем root в stdin, как у «Перезагрузки»);
//  5. окно настройки принтеров открывается на компьютере пользователя,
//     а не на сервере.
//
// На РЕД ОС/Debian sshd по умолчанию разрешает X11Forwarding; если нет —
// в журнале появляется понятная ошибка.

import (
        "crypto/rand"
        "encoding/hex"
        "fmt"
        "io"
        "net"
        "os"
        "strconv"
        "strings"
        "sync"
        "time"

        "golang.org/x/crypto/ssh"
)

// x11res — результат X11-сессии (вывод + ошибка) из фоновой горутины.
type x11res struct {
        out string
        err error
}

// x11ReqPayload — payload запроса "x11-req" (RFC 4254, раздел 6.3).
// Порядок полей важен: ssh.Marshal кодирует их ровно в этом порядке
// (bool single_connection, string auth protocol, string auth cookie,
// uint32 screen number).
type x11ReqPayload struct {
        SingleConnection bool
        AuthProtocol     string
        AuthCookie       string
        ScreenNumber     uint32
}

// xDisplayAddrs разбирает значение $DISPLAY в формате [host]:N[.M] и
// возвращает путь локального unix-сокета (для дисплеев без хоста) и
// TCP-адрес 6000+N (для «localhost:N» и «host:N»).
func xDisplayAddrs(disp string) (unixPath, tcpAddr string, err error) {
        disp = strings.TrimSpace(disp)
        i := strings.LastIndex(disp, ":")
        if i < 0 {
                return "", "", fmt.Errorf("неверный формат DISPLAY: %q", disp)
        }
        host := disp[:i]
        num := disp[i+1:]
        if dot := strings.Index(num, "."); dot >= 0 {
                num = num[:dot]
        }
        n, cerr := strconv.Atoi(num)
        if cerr != nil || n < 0 || n > 65535-6000 {
                return "", "", fmt.Errorf("неверный номер дисплея в DISPLAY: %q", disp)
        }
        if host == "" || host == "unix" {
                return fmt.Sprintf("/tmp/.X11-unix/X%d", n), fmt.Sprintf("127.0.0.1:%d", 6000+n), nil
        }
        if host == "localhost" {
                host = "127.0.0.1"
        }
        return "", fmt.Sprintf("%s:%d", host, 6000+n), nil
}

// dialLocalXDisplay подключается к локальному X-серверу: сначала unix-сокет
// (/tmp/.X11-unix/XN), при неудаче — TCP localhost:6000+N (та же схема
// выбора, что у Xlib).
func dialLocalXDisplay(disp string) (net.Conn, error) {
        unixPath, tcpAddr, err := xDisplayAddrs(disp)
        if err != nil {
                return nil, err
        }
        if unixPath != "" {
                if c, derr := net.Dial("unix", unixPath); derr == nil {
                        return c, nil
                }
        }
        return net.Dial("tcp", tcpAddr)
}

// randomX11Cookie — 16 случайных байт в hex (как у `ssh -Y`).
func randomX11Cookie() string {
        b := make([]byte, 16)
        if _, err := rand.Read(b); err != nil {
                // crypto/rand не подводит практически никогда; нейтральный cookie
                // хуже «случайного», но соединение с X-сервером всё равно пройдёт
                return "00000000000000000000000000000000"
        }
        return hex.EncodeToString(b)
}

// x11ForwardOn регистрирует приёмник X11-каналов соединения cl и мостом
// перекидывает их на локальный дисплей. ОБЯЗАТЕЛЬНО вызвать ДО отправки
// "x11-req": если sshd откроет канал, когда приёмника ещё нет, X-приложение
// получит отказ в подключении.
func x11ForwardOn(cl *ssh.Client) error {
        disp := os.Getenv("DISPLAY")
        if strings.TrimSpace(disp) == "" {
                return fmt.Errorf("переменная DISPLAY пуста: на этом компьютере нет X11-дисплея")
        }
        // проверяем локальный дисплей заранее: иначе X-каналы будут молча
        // зависать, а пользователь не поймёт, что окно некуда открывать
        if probe, err := dialLocalXDisplay(disp); err == nil {
                _ = probe.Close()
        } else {
                return fmt.Errorf("локальный X-сервер недоступен (DISPLAY=%s): %v", disp, err)
        }
        ch := cl.HandleChannelOpen("x11")
        if ch == nil {
                return fmt.Errorf("X11-канал уже занят другим форвардингом")
        }
        go func() {
                defer crashRecover("SSH: X11-приёмник")
                for nc := range ch {
                        go bridgeX11Channel(nc, disp)
                }
        }()
        return nil
}

// bridgeX11Channel принимает X11-канал от sshd и проксирует его в обе
// стороны на локальный X-сервер (данные X11 — прозрачный поток байтов).
func bridgeX11Channel(nc ssh.NewChannel, disp string) {
        ch, _, err := nc.Accept()
        if err != nil {
                return
        }
        xconn, err := dialLocalXDisplay(disp)
        if err != nil {
                _ = ch.Close()
                return
        }
        var wg sync.WaitGroup
        wg.Add(2)
        go func() {
                defer wg.Done()
                _, _ = io.Copy(ch, xconn)
                _ = ch.Close()
        }()
        go func() {
                defer wg.Done()
                _, _ = io.Copy(xconn, ch)
                _ = xconn.Close()
        }()
        wg.Wait()
        _ = ch.Close()
        _ = xconn.Close()
}

// execX11Command выполняет команду в новой сессии с X11-форвардингом —
// аналог `ssh -Y хост команда`. Возвращает объединённый вывод.
// GUI-приложения живут до закрытия окна, поэтому таймаут задают большим.
func execX11Command(cl *ssh.Client, cmd string, timeoutSec int) (string, error) {
        if err := x11ForwardOn(cl); err != nil {
                return "", err
        }
        ch := make(chan x11res, 1)
        sessCh := make(chan *ssh.Session, 1)
        go func() {
                defer crashRecover("SSH: X11-сессия")
                sess, err := cl.NewSession()
                if err != nil {
                        ch <- x11res{"", err}
                        return
                }
                sessCh <- sess
                defer sess.Close()
                // WantReply=true: sshd отвечает отказом, если X11Forwarding выключен
                ok, err := sess.SendRequest("x11-req", true, ssh.Marshal(x11ReqPayload{
                        AuthProtocol: "MIT-MAGIC-COOKIE-1",
                        AuthCookie:   randomX11Cookie(),
                }))
                if err != nil {
                        ch <- x11res{"", fmt.Errorf("X11-запрос: %v", err)}
                        return
                }
                if !ok {
                        ch <- x11res{"", fmt.Errorf("хост отказал в X11-форвардинге (в /etc/ssh/sshd_config запрещён X11Forwarding)")}
                        return
                }
                out, err := sess.CombinedOutput(cmd)
                ch <- x11res{string(out), err}
        }()
        return waitX11Result(ch, sessCh, timeoutSec, "")
}

// execX11SuCommand выполняет готовую удалённую строку через su с паролем
// root в stdin (как ExecRoot у «Перезагрузки»), но в сессии с X11-форвардингом.
// ВАЖНО: команда приходит как есть — раскрытие $DISPLAY/$HOME происходит
// в удалённой оболочке пользователя, поэтому su получает уже конкретные
// значения (cookie форвардинга лежит в .Xauthority пользователя).
func execX11SuCommand(cl *ssh.Client, remoteCmd, rootPass string, timeoutSec int) (string, error) {
        if err := x11ForwardOn(cl); err != nil {
                return "", err
        }
        ch := make(chan x11res, 1)
        sessCh := make(chan *ssh.Session, 1)
        go func() {
                defer crashRecover("SSH: X11-su-сессия")
                sess, err := cl.NewSession()
                if err != nil {
                        ch <- x11res{"", err}
                        return
                }
                sessCh <- sess
                defer sess.Close()
                ok, err := sess.SendRequest("x11-req", true, ssh.Marshal(x11ReqPayload{
                        AuthProtocol: "MIT-MAGIC-COOKIE-1",
                        AuthCookie:   randomX11Cookie(),
                }))
                if err != nil {
                        ch <- x11res{"", fmt.Errorf("X11-запрос: %v", err)}
                        return
                }
                if !ok {
                        ch <- x11res{"", fmt.Errorf("хост отказал в X11-форвардинге (в /etc/ssh/sshd_config запрещён X11Forwarding)")}
                        return
                }
                sess.Stdin = strings.NewReader(rootPass + "\n")
                var buf syncBuffer
                sess.Stdout = &buf
                sess.Stderr = &buf
                runErr := sess.Run(remoteCmd)
                ch <- x11res{buf.String(), runErr}
        }()
        return waitX11Result(ch, sessCh, timeoutSec, "root")
}

// waitX11Result ждёт завершения X11-сессии с таймаутом; при таймауте
// сессия закрывается (удаётся и удалённое GUI-приложение).
func waitX11Result(ch chan x11res, sessCh chan *ssh.Session, timeoutSec int, kind string) (string, error) {
        timeout := time.Duration(timeoutSec) * time.Second
        if timeoutSec <= 0 {
                timeout = 24 * time.Hour // GUI живёт, пока окно не закроют
        }
        timer := time.NewTimer(timeout)
        defer timer.Stop()
        var sess *ssh.Session
        for sess == nil {
                select {
                case r := <-ch:
                        return r.out, r.err
                case s := <-sessCh:
                        sess = s
                case <-timer.C:
                        return "", fmt.Errorf("таймаут X11-сессии (%d с)", timeoutSec)
                }
        }
        select {
        case r := <-ch:
                if r.err != nil && kind != "" {
                        return r.out, fmt.Errorf("su: %v", r.err)
                }
                return r.out, r.err
        case <-timer.C:
                _ = sess.Close() // убивает и удалённое приложение
                <-ch
                return "", fmt.Errorf("таймаут X11-сессии (%d с)", timeoutSec)
        }
}

// printerRemoteCommand — строка для удалённой оболочки. $DISPLAY и $HOME
// раскрываются оболочкой ПОЛЬЗОВАТЕЛЯ в той же сессии, где sshd назначил
// форвардинг-дисплей и дописал cookie в .Xauthority пользователя — поэтому
// даже после su (HOME уже /root) XAUTHORITY указывает на cookie пользователя.
func printerRemoteCommand(app string, asRoot bool) string {
        envPart := `env DISPLAY="$DISPLAY" XAUTHORITY="$HOME/.Xauthority" ` + app
        if asRoot {
                // двойные кавычки: $DISPLAY/$HOME раскрывает оболочка ПОЛЬЗОВАТЕЛЯ
                // ещё до su; внутренние кавычки экранируются для этой же оболочки
                return `su root -c "` + strings.ReplaceAll(envPart, `"`, `\"`) + `"`
        }
        return envPart
}

// runPrinterAction — кнопка «Принтеры» (v1.21.0): открыть окно настройки
// принтеров (system-config-printer) выбранного хоста НА ЭТОМ компьютере
// через SSH X11-форвардинг. Одно нажатие вместо: ssh -Y, «yes», su, команда.
func runPrinterAction(ips []string) {
        if len(ips) == 0 {
                warnDialog(app.window, "Отметьте хост в списке слева")
                return
        }
        if len(ips) > 1 {
                warnDialog(app.window, "Окно настройки принтеров открывается с ОДНОГО хоста.\nСейчас выбрано несколько — оставьте один и нажмите ещё раз.")
                return
        }
        if !needCreds() {
                return
        }
        ip := ips[0]
        if strings.TrimSpace(os.Getenv("DISPLAY")) == "" {
                warnDialog(app.window, "На этом компьютере не найден X11-дисплей (пустая переменная DISPLAY).\n"+
                        "Окно хоста некуда открывать. В Wayland-сеансе DISPLAY задаёт XWayland —\n"+
                        "запустите программу из терминала этого сеанса.")
                return
        }
        asRoot := store.State.UseRoot && store.State.Username != "root"
        if asRoot && store.RootPassword() == "" {
                warnDialog(app.window, "Включён root-режим, но пароль root не задан.\n"+
                        "Укажите «Пароль root (su)» в панели «Действия» — с ним окно принтеров\n"+
                        "откроется с правами root.")
                return
        }
        logf("info", "🖨 Принтеры: подключаюсь к %s (SSH X11-форвардинг)…", ip)
        glibIdle(func() { app.setStatus("Принтеры: подключение к " + ip + "…") })
        goSafe("Принтеры", func() {
                started := time.Now()
                creds := buildCreds(ip)
                cl, err := Connect(creds)
                if err != nil {
                        logf("fail", "🖨 Принтеры %s: подключение не удалось: %v", ip, err)
                        auditAppend(AuditEntry{Action: "Принтеры", Hosts: []string{ip}, Fail: 1, Seconds: time.Since(started).Seconds()})
                        return
                }
                defer cl.Close()
                // окно живёт, пока пользователь его не закроет — таймаут сутки
                const guiTimeout = 86400
                var out string
                if asRoot {
                        out, err = execX11SuCommand(cl, printerRemoteCommand("system-config-printer", true), store.RootPassword(), guiTimeout)
                } else {
                        out, err = execX11Command(cl, printerRemoteCommand("system-config-printer", false), guiTimeout)
                }
                out = strings.TrimSpace(redactSecrets(out))
                if err != nil {
                        lo := strings.ToLower(out + " " + err.Error())
                        switch {
                        case strings.Contains(lo, "command not found"):
                                logf("fail", "🖨 Принтеры %s: system-config-printer не установлен на хосте (dnf install system-config-printer)", ip)
                        case strings.Contains(lo, "таймаут x11-сессии"):
                                logf("warn", "🖨 Принтеры %s: сессия остановлена по таймауту (%d с)", ip, guiTimeout)
                        case strings.Contains(lo, "отказал в x11-форвардинге"):
                                logf("fail", "🖨 Принтеры %s: на хосте выключен X11Forwarding — включите «X11Forwarding yes» в /etc/ssh/sshd_config и перезапустите sshd", ip)
                        case strings.Contains(lo, "invalid mit-magic-cookie") || strings.Contains(lo, "authorization required"):
                                logf("fail", "🖨 Принтеры %s: X11-авторизация не прошла (cookie в .Xauthority пользователя не найден)", ip)
                        default:
                                logf("fail", "🖨 Принтеры %s: %v%s", ip, err, outTail(out))
                        }
                        auditAppend(AuditEntry{Action: "Принтеры", Hosts: []string{ip}, Fail: 1, Seconds: time.Since(started).Seconds()})
                        return
                }
                logf("ok", "🖨 Принтеры %s: окно закрыто (приложение завершилось)", ip)
                auditAppend(AuditEntry{Action: "Принтеры", Hosts: []string{ip}, OK: 1, Seconds: time.Since(started).Seconds()})
        })
}

// outTail — короткий «хвост» вывода для журнала (последняя содержательная
// строка, обрезанная до 160 символов).
func outTail(out string) string {
        lines := strings.Split(strings.TrimSpace(out), "\n")
        for i := len(lines) - 1; i >= 0; i-- {
                if s := strings.TrimSpace(lines[i]); s != "" {
                        return " — " + truncateOut(s, 160)
                }
        }
        return ""
}
