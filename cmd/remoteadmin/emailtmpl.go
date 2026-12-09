package main

import (
        "bytes"
        "crypto/tls"
        "encoding/base64"
        "fmt"
        "html"
        "image/png"
        "net"
        "net/smtp"
        "os"
        "strconv"
        "strings"
        "time"
)

// emailtmpl.go — письма с логотипом и HTML-оформлением (v1.16.0).
//
// Раньше письма были простым текстом. Теперь:
//  - тема = «[RemoteAdmin] Задача — хосты — время» (просили: «в теме — какая
//    задача сделалась и какой хост и время»);
//  - тело — HTML с логотипом программы (встроен в письмо как image/png с
//    Content-ID <logo>, рисуется программно — logoImage), цветным статусом
//    и таблицей результатов; текстовая альтернатива сохраняется;
//  - письма можно включать ПО КАТЕГОРИЯМ: задачи планировщика, ручные
//    запуски, сценарии, алерты «диск переполняется», ежедневная сводка
//    («Сегодня все отлично» или список проблем).

// ---------- классификация источника задачи ----------

// taskSource определяет категорию задачи по её имени в журнале:
//
//      scheduler — запущена планировщиком (префикс «⏰»);
//      chain     — сценарий (префикс «🔗»);
//      manual    — ручной запуск (плейбук, шаблон, действие, быстрая команда).
func taskSource(taskName string) string {
        switch {
        case strings.HasPrefix(taskName, "⏰"):
                return "scheduler"
        case strings.HasPrefix(taskName, "🔗"):
                return "chain"
        }
        return "manual"
}

// emailCategoryEnabled — разрешено ли письмо для этой задачи с учётом галочек.
// Если НИ одна категория не включена, письма о задачах не шлются вовсе
// (в v1.15 письма шлись всегда при заполненном SMTP — поведение меняется,
// о чём написано в описании релиза и в настройках).
func emailCategoryEnabled(taskName string) bool {
        s := store.State.Settings
        switch taskSource(taskName) {
        case "scheduler":
                return s.EmailOnScheduler
        case "chain":
                return s.EmailOnChains
        default:
                return s.EmailOnPlaybook
        }
}

// ---------- логотип для письма ----------

var emailLogoPNG []byte

// emailLogo возвращает PNG логотипа 128×128 (рендерится один раз).
func emailLogo() []byte {
        if emailLogoPNG == nil {
                var buf bytes.Buffer
                if err := png.Encode(&buf, logoImage(128)); err == nil {
                        emailLogoPNG = buf.Bytes()
                }
        }
        return emailLogoPNG
}

// ---------- тема письма ----------

// emailSubject — «в теме: какая задача сделалась, какой хост и время»
// (просьба пользователя v1.16.0).
func emailSubject(task, hosts, status string, when time.Time) string {
        if len(hosts) > 34 {
                hosts = hosts[:31] + "…"
        }
        return fmt.Sprintf("[RemoteAdmin] %s — %s — %s (%s)", task, hosts, when.Format("15:04"), statusRU(status))
}

func statusRU(st string) string {
        switch st {
        case "ok":
                return "успешно"
        case "warn":
                return "с предупреждением"
        case "fail":
                return "с ошибками"
        case "alert":
                return "внимание"
        }
        return st
}

func statusColor(st string) string {
        switch st {
        case "ok":
                return "#2e7d32"
        case "warn":
                return "#b26a00"
        case "fail", "alert":
                return "#c62828"
        }
        return "#3949ab"
}

// ---------- HTML-оформление ----------

// eventHTML строит HTML-тело письма о задаче: шапка с логотипом, статус,
// таблица результатов.
func eventHTML(ev HookEvent, extra string) string {
        col := statusColor(ev.Status)
        var hb strings.Builder
        hb.WriteString("<div style=\"font-family:'Segoe UI',Arial,sans-serif;max-width:640px;margin:0 auto;border:1px solid #d5dbe6;border-radius:12px;overflow:hidden\">")
        // шапка с логотипом
        hb.WriteString("<div style=\"background:#f4f6fb;padding:14px 20px;border-bottom:1px solid #d5dbe6\">")
        hb.WriteString("<table style=\"border-collapse:collapse\"><tr>")
        if logo := emailLogo(); len(logo) > 0 {
                hb.WriteString("<td style=\"padding-right:12px\"><img src=\"cid:logo\" width=\"40\" height=\"40\" alt=\"RemoteAdmin\" style=\"border-radius:8px;display:block\"></td>")
        }
        hb.WriteString("<td><span style=\"font-size:17px;font-weight:700;color:#2c3550\">RemoteAdmin</span><br>")
        hb.WriteString("<span style=\"font-size:12px;color:#7a8399\">управление группой хостов · версия " + html.EscapeString(ev.Version) + "</span></td>")
        hb.WriteString("</tr></table></div>")
        // статус
        hb.WriteString("<div style=\"padding:16px 20px 6px 20px\">")
        hb.WriteString("<div style=\"font-size:15px;font-weight:700;color:" + col + "\">" + statusIcon(ev.Status) + " Задача «" + html.EscapeString(ev.Task) + "» завершена: " + statusRU(ev.Status) + "</div>")
        hb.WriteString("<div style=\"font-size:12px;color:#7a8399;margin-top:2px\">" + html.EscapeString(ev.Time) + "</div>")
        hb.WriteString("</div>")
        // таблица результатов
        hb.WriteString("<table style=\"width:calc(100% - 40px);margin:8px 20px;border-collapse:collapse;font-size:13px\">")
        row := func(k, v string) {
                hb.WriteString("<tr><td style=\"padding:6px 10px;color:#7a8399;width:130px;border-bottom:1px solid #eef1f7\">" + k + "</td>" +
                        "<td style=\"padding:6px 10px;color:#2c3550;border-bottom:1px solid #eef1f7\">" + v + "</td></tr>")
        }
        row("Всего хостов", fmt.Sprintf("%d", ev.Total))
        row("Успешно", fmt.Sprintf("<span style=\"color:#2e7d32;font-weight:700\">%d</span>", ev.OK))
        row("Ошибок", fmt.Sprintf("<span style=\"color:%s;font-weight:700\">%d</span>", map[bool]string{true: "#c62828", false: "#7a8399"}[ev.Failed > 0], ev.Failed))
        if ev.Warn > 0 {
                row("Предупреждений", fmt.Sprintf("<span style=\"color:#b26a00;font-weight:700\">%d</span>", ev.Warn))
        }
        if len(ev.Hosts) > 0 {
                row("Хосты", html.EscapeString(strings.Join(ev.Hosts, ", ")))
        }
        hb.WriteString("</table>")
        if extra != "" {
                hb.WriteString("<div style=\"padding:4px 20px 10px 20px;font-size:12px;color:#555f77\">" + extra + "</div>")
        }
        hb.WriteString("<div style=\"background:#f4f6fb;padding:10px 20px;font-size:11px;color:#9aa3b8;border-top:1px solid #d5dbe6\">Письмо отправлено автоматически " + AppName + " " + AppVersion + "</div>")
        hb.WriteString("</div>")
        return hb.String()
}

func statusIcon(st string) string {
        switch st {
        case "ok":
                return "✔"
        case "warn":
                return "⚠"
        case "fail", "alert":
                return "✖"
        }
        return "•"
}

// eventPlain — текстовая альтернатива (для клиентов без HTML).
func eventPlain(ev HookEvent) string {
        return hookEventText(ev)
}

// ---------- сборка MIME-письма ----------

// buildEmailMessage собирает MIME-сообщение: multipart/related →
// alternative(plain, html) + логотип image/png (Content-ID <logo>).
// Если html пуст — обычное текстовое письмо (как в v1.15).
func buildEmailMessage(from string, rcpts []string, subject, plain, htmlBody string, logo []byte) []byte {
        var b bytes.Buffer
        boundary := "RA-bound-" + fmt.Sprintf("%d", time.Now().UnixNano())
        b.WriteString("From: " + from + "\r\n")
        b.WriteString("To: " + strings.Join(rcpts, ", ") + "\r\n")
        b.WriteString("Subject: " + mimeQEncode(subject) + "\r\n")
        b.WriteString("X-Mailer: " + AppName + "/" + AppVersion + "\r\n")
        b.WriteString("Date: " + time.Now().Format(time.RFC1123Z) + "\r\n")
        b.WriteString("MIME-Version: 1.0\r\n")
        if htmlBody == "" || len(logo) == 0 {
                b.WriteString("Content-Type: text/plain; charset=UTF-8\r\n\r\n")
                b.WriteString(plain)
                b.WriteString("\r\n")
                return b.Bytes()
        }
        b.WriteString("Content-Type: multipart/related; boundary=\"" + boundary + "\"\r\n\r\n")
        b.WriteString("--" + boundary + "\r\n")
        alt := "RA-alt-" + fmt.Sprintf("%d", time.Now().UnixNano())
        b.WriteString("Content-Type: multipart/alternative; boundary=\"" + alt + "\"\r\n\r\n")
        b.WriteString("--" + alt + "\r\n")
        b.WriteString("Content-Type: text/plain; charset=UTF-8\r\n\r\n")
        b.WriteString(plain + "\r\n")
        b.WriteString("--" + alt + "\r\n")
        b.WriteString("Content-Type: text/html; charset=UTF-8\r\n\r\n")
        b.WriteString(htmlBody + "\r\n")
        b.WriteString("--" + alt + "--\r\n")
        b.WriteString("--" + boundary + "\r\n")
        b.WriteString("Content-Type: image/png; name=\"logo.png\"\r\n")
        b.WriteString("Content-Transfer-Encoding: base64\r\n")
        b.WriteString("Content-ID: <logo>\r\n")
        b.WriteString("Content-Disposition: inline; filename=\"logo.png\"\r\n\r\n")
        enc := base64.StdEncoding
        chunked := enc.EncodeToString(logo)
        for i := 0; i < len(chunked); i += 76 {
                end := i + 76
                if end > len(chunked) {
                        end = len(chunked)
                }
                b.WriteString(chunked[i:end] + "\r\n")
        }
        b.WriteString("--" + boundary + "--\r\n")
        return b.Bytes()
}

// mimeQEncode — кодирование темы для не-ASCII символов (RFC 2047 B-кодирование).
func mimeQEncode(s string) string {
        // если только печатные ASCII — отправляем как есть
        ascii := true
        for _, r := range s {
                if r < 32 || r > 126 {
                        ascii = false
                        break
                }
        }
        if ascii {
                return s
        }
        return "=?UTF-8?B?" + base64.StdEncoding.EncodeToString([]byte(s)) + "?="
}

// smtpSendMIME — отправка уже собранного MIME-сообщения.
// Подключение/шифрование/аутентификация — та же логика, что и в smtpSend
// (notifyhook.go): порт 465 — TLS сразу, STARTTLS на 587/25, AUTH PLAIN/LOGIN.
func smtpSendMIME(addr, user, pass, from, to string, ssl, noVerify bool, raw []byte) error {
        if from == "" {
                from = user
        }
        rcpts := splitRecipients(to)
        if len(rcpts) == 0 {
                return fmt.Errorf("не указан получатель")
        }
        host, portStr, err := net.SplitHostPort(addr)
        if err != nil {
                host = strings.TrimSpace(addr)
                if host == "" {
                        return fmt.Errorf("не указан SMTP-сервер")
                }
                if ssl {
                        portStr = "465"
                } else {
                        portStr = "587"
                }
                addr = net.JoinHostPort(host, portStr)
        }
        port, _ := strconv.Atoi(portStr)
        implicitTLS := ssl || port == 465 || port == 4465

        tlsc := &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
        if noVerify {
                tlsc.InsecureSkipVerify = true
        }
        dialer := &net.Dialer{Timeout: 10 * time.Second}
        var conn net.Conn
        var c *smtp.Client
        if implicitTLS {
                conn, err = tls.DialWithDialer(dialer, "tcp", addr, tlsc)
                if err != nil {
                        es := err.Error()
                        if strings.Contains(es, "unknown authority") || strings.Contains(es, "certificate") || strings.Contains(es, "x509") {
                                return fmt.Errorf("TLS-подключение к %s: %v\nЭто корпоративный/самоподписанный сертификат. Включите в настройках галку «Не проверять TLS-сертификат сервера» и повторите.", addr, err)
                        }
                        return fmt.Errorf("TLS-подключение к %s: %v", addr, err)
                }
                c, err = smtp.NewClient(conn, host)
        } else {
                conn, err = dialer.Dial("tcp", addr)
                if err == nil {
                        c, err = smtp.NewClient(conn, host)
                }
        }
        if err != nil {
                return err
        }
        defer c.Close()
        conn.SetDeadline(time.Now().Add(60 * time.Second))
        if err := c.Hello("localhost"); err != nil {
                return fmt.Errorf("EHLO: %v", err)
        }
        if !implicitTLS {
                if ok, _ := c.Extension("STARTTLS"); ok {
                        if err := c.StartTLS(tlsc); err != nil {
                                return fmt.Errorf("STARTTLS: %v", err)
                        }
                }
        }
        if user != "" {
                if err := tryAuth(c, user, pass, host); err != nil {
                        return err
                }
        }
        if err := c.Mail(from); err != nil {
                return fmt.Errorf("MAIL FROM: %v", err)
        }
        for _, r := range rcpts {
                if err := c.Rcpt(r); err != nil {
                        return fmt.Errorf("RCPT %s: %v", r, err)
                }
        }
        w, err := c.Data()
        if err != nil {
                return err
        }
        if _, err := w.Write(raw); err != nil {
                return err
        }
        if err := w.Close(); err != nil {
                return fmt.Errorf("DATA: %v", err)
        }
        return c.Quit()
}

// ---------- события задач ----------

// smtpPassReady — проверка готовности SMTP-отправки (v1.18.0).
// Жалоба пользователя: «тестовая отправка работает, а по событиям —
// AUTH: сервер отклонил логин/пароль, хотя всё указано». Причины:
// 1) пароль хранится зашифрованным и при сбое расшифровки (ключ машины
// поменялся) раньше подставлялся шифротекст; 2) пароль просто не был
// сохранён. Теперь — явная диагностика вместо невнятного ответа сервера.
func smtpPassReady(s Settings) error {
        if s.EmailSMTP == "" || s.EmailTo == "" {
                return fmt.Errorf("SMTP не настроен")
        }
        if s.EmailUser != "" && store.EmailPass() == "" {
                return fmt.Errorf("пароль SMTP пуст (не расшифрован или не сохранён). Откройте Настройки → e-mail и введите «пароль приложения» заново, затем «Применить»")
        }
        return nil
}

// sendEventEmail (v1.16.0) — письмо о завершении задачи:
// тема = «задача — хосты — время», тело HTML с логотипом или текст.
func sendEventEmail(ev HookEvent) error {
        s := store.State.Settings
        if err := smtpPassReady(s); err != nil {
                logf("warn", "✉ E-mail: %v", err)
                return err
        }
        rcpts := splitRecipients(s.EmailTo)
        from := s.EmailFrom
        if from == "" {
                from = s.EmailUser
        }
        when, _ := time.ParseInLocation("2006-01-02 15:04:05", ev.Time, time.Local)
        if when.IsZero() {
                when = time.Now()
        }
        subject := emailSubject(ev.Task, strings.Join(ev.Hosts, ", "), ev.Status, when)
        plain := eventPlain(ev)
        var htmlB string
        if s.EmailHTML {
                htmlB = eventHTML(ev, "")
        }
        raw := buildEmailMessage(from, rcpts, subject, plain, htmlB, emailLogo())
        err := smtpSendMIME(s.EmailSMTP, s.EmailUser, store.EmailPass(), from, s.EmailTo, s.EmailSSL, s.EmailNoVerify, raw)
        if err != nil {
                logf("warn", "✉ E-mail: %v", err)
        } else {
                logf("ok", "✉ Письмо отправлено: %s → %s", s.EmailTo, ev.Task)
        }
        return err
}

// ---------- алерты мониторинга ----------

var alertMu = make(chan struct{}, 1) // сериализация доступа к lastAlert

// lastAlert — «хост+тип» → время последнего письма (не чаще раза в 6 часов).
var lastAlert = map[string]time.Time{}

// sendMonitorAlert шлёт письмо-алерт по условию мониторинга (диск/RAM/load).
// Троттлинг: один хост + один тип — не чаще раза в 6 часов, иначе при
// интервале 5 с почта ушла бы в спам.
func sendMonitorAlert(ip, kind string, pct float64, threshold int) error {
        s := store.State.Settings
        if err := smtpPassReady(s); err != nil {
                return err
        }
        select {
        case alertMu <- struct{}{}:
                defer func() { <-alertMu }()
        default:
                return fmt.Errorf("алерт уже отправляется")
        }
        key := kind + ":" + ip
        if t, ok := lastAlert[key]; ok && time.Since(t) < 6*time.Hour {
                return fmt.Errorf("уже отправлено недавно")
        }
        lastAlert[key] = time.Now()

        host := hostDisp(ip)
        when := time.Now()
        var title, detail string
        switch kind {
        case "disk":
                title = fmt.Sprintf("Диск на «%s» занят на %.0f%% (порог %d%%)", host, pct, threshold)
                detail = fmt.Sprintf("Свободное место почти закончилось. Проверьте большие файлы и логи: шаблон «Крупные файлы (100МБ+)» или команда <code>du -x --max-depth=2 / | sort -n | tail -20</code>.")
        case "mem":
                title = fmt.Sprintf("RAM на «%s» занята на %.0f%%", host, pct)
                detail = "Проверьте процессы: <code>ps aux --sort=-rss | head -15</code>."
        case "load":
                title = fmt.Sprintf("Высокая нагрузка на «%s»: load average %.2f", host, pct)
                detail = "Проверьте, какие процессы создают нагрузку: <code>top -b -n1 | head -20</code>."
        }
        rcpts := splitRecipients(s.EmailTo)
        from := s.EmailFrom
        if from == "" {
                from = s.EmailUser
        }
        subject := emailSubject(kindAlertLabel(kind, host), ip, "alert", when)
        plain := fmt.Sprintf("%s\n\nХост: %s (%s)\nВремя: %s\n\nЭто автоматический алерт мониторинга RemoteAdmin (не чаще 1 письма в 6 часов на условие).\n",
                title, host, ip, when.Format("2006-01-02 15:04:05"))
        var htmlB string
        if s.EmailHTML {
                htmlB = alertHTML(title, detail, ip)
        }
        raw := buildEmailMessage(from, rcpts, subject, plain, htmlB, emailLogo())
        err := smtpSendMIME(s.EmailSMTP, s.EmailUser, store.EmailPass(), from, s.EmailTo, s.EmailSSL, s.EmailNoVerify, raw)
        if err != nil {
                logf("warn", "✉ Алерт-письмо: %v", err)
        } else {
                logf("ok", "✉ Алерт отправлен на почту: %s — %s", host, statusRU("alert"))
        }
        return err
}

func kindAlertLabel(kind, host string) string {
        switch kind {
        case "disk":
                return "Диск переполнен — " + host
        case "mem":
                return "Память — " + host
        case "load":
                return "Нагрузка — " + host
        }
        return "Алерты — " + host
}

// alertHTML — письмо-алерт: та же шапка с логотипом, красная плашка.
func alertHTML(title, detail, ip string) string {
        col := statusColor("alert")
        var hb strings.Builder
        hb.WriteString("<div style=\"font-family:'Segoe UI',Arial,sans-serif;max-width:640px;margin:0 auto;border:1px solid #d5dbe6;border-radius:12px;overflow:hidden\">")
        hb.WriteString("<div style=\"background:#f4f6fb;padding:14px 20px;border-bottom:1px solid #d5dbe6\">")
        hb.WriteString("<table style=\"border-collapse:collapse\"><tr>")
        if logo := emailLogo(); len(logo) > 0 {
                hb.WriteString("<td style=\"padding-right:12px\"><img src=\"cid:logo\" width=\"40\" height=\"40\" alt=\"RemoteAdmin\" style=\"border-radius:8px;display:block\"></td>")
        }
        hb.WriteString("<td><span style=\"font-size:17px;font-weight:700;color:#2c3550\">RemoteAdmin</span><br>")
        hb.WriteString("<span style=\"font-size:12px;color:#7a8399\">алерт мониторинга · версия " + AppVersion + "</span></td>")
        hb.WriteString("</tr></table></div>")
        hb.WriteString("<div style=\"padding:16px 20px\">")
        hb.WriteString("<div style=\"font-size:15px;font-weight:700;color:" + col + "\">✖ " + html.EscapeString(title) + "</div>")
        hb.WriteString("<div style=\"font-size:13px;color:#555f77;margin-top:8px\">" + detail + "</div>")
        hb.WriteString("<div style=\"font-size:12px;color:#7a8399;margin-top:8px\">Хост: " + html.EscapeString(ip) + " · Время: " + time.Now().Format("2006-01-02 15:04:05") + "</div>")
        hb.WriteString("</div>")
        hb.WriteString("<div style=\"background:#f4f6fb;padding:10px 20px;font-size:11px;color:#9aa3b8;border-top:1px solid #d5dbe6\">Письмо отправлено автоматически " + AppName + " " + AppVersion + " · повтор по этому условию — не чаще 1 раза в 6 часов</div>")
        hb.WriteString("</div>")
        return hb.String()
}

// ---------- ежедневная сводка ----------

// digestEntry — одна строка сводки.
type digestEntry struct {
        Time  string
        Task  string
        OK    int
        Fail  int
        Warn  int
        Hosts string
}

// digestCheck проверяет по времени: пора ли слать ежедневную сводку.
// Вызывается из schedulerTick (раз в 20 с), шлёт не чаще раза в сутки.
func digestCheck() {
        s := store.State.Settings
        if !s.EmailDigest || s.EmailSMTP == "" || s.EmailTo == "" {
                return
        }
        hhmm := strings.TrimSpace(s.EmailDigestTime)
        if hhmm == "" {
                hhmm = "08:00"
        }
        now := time.Now()
        target, err := time.ParseInLocation("15:04", hhmm, time.Local)
        if err != nil {
                return
        }
        // окно: совпал час и минута (tick в 20 с гарантирует попадание)
        if now.Hour() != target.Hour() || now.Minute() != target.Minute() {
                return
        }
        today := now.Format("2006-01-02")
        if s.LastDigestDate == today {
                return
        }
        s.LastDigestDate = today
        _ = store.Save()
        goSafe("ежедневная сводка", func() {
                if err := sendDailyDigest(); err != nil {
                        logf("warn", "✉ Ежедневная сводка: %v", err)
                }
        })
}

// sendDailyDigest собирает результаты за сегодня (из аудита) и шлёт письмо:
// «Сегодня все отлично» или список проблем (просьба пользователя v1.16.0).
func sendDailyDigest() error {
        s := store.State.Settings
        if err := smtpPassReady(s); err != nil {
                return err
        }
        from := s.EmailFrom
        if from == "" {
                from = s.EmailUser
        }
        today := time.Now().Format("2006-01-02")
        var entries []digestEntry
        byTask := map[string]*digestEntry{}
        var order []string
        for _, e := range auditReadAll() {
                if !strings.HasPrefix(e.Time, today) {
                        continue
                }
                de, ok := byTask[e.Action]
                if !ok {
                        de = &digestEntry{Time: e.Time[11:16], Task: e.Action, Hosts: auditHostsSummary(e.Hosts)}
                        byTask[e.Action] = de
                        order = append(order, e.Action)
                }
                de.OK += e.OK
                de.Fail += e.Fail
                de.Warn += e.Warn
        }
        for _, k := range order {
                entries = append(entries, *byTask[k])
        }
        totalFail, totalWarn := 0, 0
        for _, e := range entries {
                totalFail += e.Fail
                totalWarn += e.Warn
        }
        status := "ok"
        if totalFail > 0 {
                status = "fail"
        } else if totalWarn > 0 {
                status = "warn"
        }
        when := time.Now()
        subject := emailSubject("Ежедневная сводка", fmt.Sprintf("%d задач", len(entries)), status, when)

        // текст
        var tb strings.Builder
        if totalFail == 0 && totalWarn == 0 {
                tb.WriteString("Сегодня все отлично: проблем не зафиксировано.\n")
        } else {
                tb.WriteString(fmt.Sprintf("Сегодня: ошибок %d, предупреждений %d.\n\n", totalFail, totalWarn))
                for _, e := range entries {
                        if e.Fail > 0 || e.Warn > 0 {
                                fmt.Fprintf(&tb, "%s — %s: ОК %d, ошибок %d, предупреждений %d (%s)\n", e.Time, e.Task, e.OK, e.Fail, e.Warn, e.Hosts)
                        }
                }
        }
        if len(entries) == 0 {
                tb.WriteString("Задач сегодня не было.\n")
        } else {
                fmt.Fprintf(&tb, "\nВсего задач за день: %d\n", len(entries))
        }
        tb.WriteString("\nХост: " + osHostname() + " · Время: " + when.Format("2006-01-02 15:04:05"))

        // HTML
        var hb strings.Builder
        hb.WriteString("<div style=\"font-family:'Segoe UI',Arial,sans-serif;max-width:640px;margin:0 auto;border:1px solid #d5dbe6;border-radius:12px;overflow:hidden\">")
        hb.WriteString("<div style=\"background:#f4f6fb;padding:14px 20px;border-bottom:1px solid #d5dbe6\">")
        hb.WriteString("<table style=\"border-collapse:collapse\"><tr>")
        if logo := emailLogo(); len(logo) > 0 {
                hb.WriteString("<td style=\"padding-right:12px\"><img src=\"cid:logo\" width=\"40\" height=\"40\" alt=\"RemoteAdmin\" style=\"border-radius:8px;display:block\"></td>")
        }
        hb.WriteString("<td><span style=\"font-size:17px;font-weight:700;color:#2c3550\">RemoteAdmin</span><br>")
        hb.WriteString("<span style=\"font-size:12px;color:#7a8399\">ежедневная сводка за " + when.Format("02.01.2006") + " · версия " + AppVersion + "</span></td>")
        hb.WriteString("</tr></table></div>")
        hb.WriteString("<div style=\"padding:16px 20px\">")
        if totalFail == 0 && totalWarn == 0 {
                hb.WriteString("<div style=\"font-size:16px;font-weight:700;color:#2e7d32\">✔ Сегодня все отлично</div>")
                hb.WriteString("<div style=\"font-size:13px;color:#555f77;margin-top:6px\">Проблем не зафиксировано" + map[bool]string{true: fmt.Sprintf(", выполнено задач: %d", len(entries)), false: ""}[len(entries) > 0] + ".</div>")
        } else {
                hb.WriteString(fmt.Sprintf("<div style=\"font-size:16px;font-weight:700;color:%s\">%s Требуется внимание: ошибок %d, предупреждений %d</div>", statusColor(status), statusIcon(status), totalFail, totalWarn))
                hb.WriteString("<table style=\"width:100%;margin-top:10px;border-collapse:collapse;font-size:13px\">")
                hb.WriteString("<tr style=\"color:#7a8399\"><th style=\"text-align:left;padding:4px 8px\">Время</th><th style=\"text-align:left;padding:4px 8px\">Задача</th><th style=\"padding:4px 8px\">ОК</th><th style=\"padding:4px 8px\">Ошибки</th><th style=\"padding:4px 8px\">Предупр.</th></tr>")
                for _, e := range entries {
                        rowCol := "#2c3550"
                        if e.Fail > 0 {
                                rowCol = "#c62828"
                        }
                        hb.WriteString(fmt.Sprintf("<tr><td style=\"padding:5px 8px;color:#7a8399\">%s</td><td style=\"padding:5px 8px\">%s</td><td style=\"padding:5px 8px;text-align:center\">%d</td><td style=\"padding:5px 8px;text-align:center;color:%s;font-weight:700\">%d</td><td style=\"padding:5px 8px;text-align:center\">%d</td></tr>",
                                e.Time, html.EscapeString(e.Task), e.OK, rowCol, e.Fail, e.Warn))
                }
                hb.WriteString("</table>")
        }
        hb.WriteString("<div style=\"font-size:12px;color:#7a8399;margin-top:10px\">Хост: " + osHostname() + " · Время: " + when.Format("15:04") + "</div>")
        hb.WriteString("</div>")
        hb.WriteString("<div style=\"background:#f4f6fb;padding:10px 20px;font-size:11px;color:#9aa3b8;border-top:1px solid #d5dbe6\">Письмо отправлено автоматически " + AppName + " " + AppVersion + "</div>")
        hb.WriteString("</div>")

        raw := buildEmailMessage(from, splitRecipients(s.EmailTo), subject, tb.String(), hb.String(), emailLogo())
        err := smtpSendMIME(s.EmailSMTP, s.EmailUser, store.EmailPass(), from, s.EmailTo, s.EmailSSL, s.EmailNoVerify, raw)
        if err != nil {
                logf("warn", "✉ Ежедневная сводка: %v", err)
        } else {
                logf("ok", "✉ Ежедневная сводка отправлена: %s (ошибок за день: %d)", s.EmailTo, totalFail)
        }
        return err
}

// osHostname — имя локальной машины (для писем).
func osHostname() string {
        h, err := os.Hostname()
        if err != nil {
                return "—"
        }
        return h
}

// ---------- тестовое письмо с новым оформлением ----------

// testEmailStyled — «Проверить e-mail (с логотипом)»: шлёт письмо в новом
// оформлении. v1.18.0: берёт значения ИЗ ПОЛЕЙ ДИАЛОГА (как и обычный
// «Проверить e-mail»), а не из хранилища. Раньше: правишь поля без
// «Применить» (или сохранённый пароль не расшифровался) — тест шёл со
// старым/шифротекстовым паролем и падал «AUTH: сервер отклонил
// логин/пароль, хотя всё указано».
func testEmailStyled(smtpAddr, user, pass, from, to string, ssl, noVerify, html bool) error {
        if strings.TrimSpace(smtpAddr) == "" || strings.TrimSpace(to) == "" {
                return fmt.Errorf("укажите сервер и получателя")
        }
        ev := HookEvent{
                Event: "test", App: AppName, Version: AppVersion,
                Task: "Тестовое письмо (новое оформление)", Status: "ok",
                Time:  time.Now().Format("2006-01-02 15:04:05"),
                Total: 0, OK: 0, Failed: 0,
                Hosts: []string{},
        }
        rcpts := splitRecipients(to)
        if from == "" {
                from = user
        }
        when, _ := time.ParseInLocation("2006-01-02 15:04:05", ev.Time, time.Local)
        subject := emailSubject(ev.Task, "тест оформления", ev.Status, when)
        htmlHint := ""
        if html {
                htmlHint = "Это демонстрация новых писем: логотип, цветной статус и таблица результатов. Включите нужные категории событий в настройках выше."
        }
        var htmlBody string
        if html {
                htmlBody = eventHTML(ev, htmlHint)
        }
        raw := buildEmailMessage(from, rcpts, subject, eventPlain(ev), htmlBody, emailLogo())
        return smtpSendMIME(smtpAddr, user, pass, from, to, ssl, noVerify, raw)
}
