package main

import (
        "encoding/base64"
        "fmt"
        "os"
        "os/exec"
        "path/filepath"
        "strings"

        "github.com/gotk3/gotk3/glib"
        "github.com/gotk3/gotk3/gtk"
)

var base64Std = base64.StdEncoding

// (autotest hooks live in dialogs.go: registerModal/unregisterModal)

// showSettingsDialog — all app settings with live theme preview.
// NB: содержимое обязательно внутри ScrolledWindow — раньше секции
// упаковывались прямо в контентную область, диалог «вытягивался» и
// нижние настройки (known_hosts) оставались за пределами экрана.
func showSettingsDialog() {
        s := store.State.Settings
        d, err := gtk.DialogNewWithButtons(
                "Настройки", app.window, gtk.DIALOG_MODAL,
                []interface{}{"Применить", gtk.RESPONSE_ACCEPT},
                []interface{}{"Отмена", gtk.RESPONSE_CANCEL},
        )
        if err != nil {
                return
        }
        defer d.Destroy()
        defer unregisterModal()
        registerModal(d)
        d.SetDefaultSize(540, 520)

        inner := boxNew(gtk.ORIENTATION_VERTICAL, 2)
        inner.SetMarginStart(12)
        inner.SetMarginEnd(12)
        inner.SetMarginTop(8)
        inner.SetMarginBottom(4)

        grid := mkGrid()
        row := 0

        // appearance
        addSection(inner, "Внешний вид")
        themeC, _ := gtk.ComboBoxTextNew()
        themeActive := 0
        for i, t := range themeList {
                themeC.AppendText(t.title)
                if t.id == activeThemeID() {
                        themeActive = i
                }
        }
        themeC.SetActive(themeActive)
        grid.attach(labelNew("Тема:"), 0, row, 1, 1)
        grid.attach(themeC, 1, row, 1, 1)
        row++

        opLabel := labelNew(fmt.Sprintf("Прозрачность: %.0f%%", s.Opacity*100))
        scale, _ := gtk.ScaleNewWithRange(gtk.ORIENTATION_HORIZONTAL, 40, 100, 1)
        scale.SetValue(s.Opacity * 100)

        scale.Connect("value-changed", func() {
                opLabel.SetText(fmt.Sprintf("Прозрачность: %.0f%%", scale.GetValue()))
        })
        grid.attach(labelNew("Прозрачность:"), 0, row, 1, 1)
        grid.attach(scale, 1, row, 1, 1)
        row++
        grid.attach(opLabel, 1, row, 1, 1)
        row++
        inner.PackStart(grid.w, false, false, 4)

        // ssh
        grid2 := mkGrid()
        row2 := 0
        addSection(inner, "SSH и выполнение")
        connSpin := spinBox(float64(s.ConnectTimeout), 1, 600)
        execSpin := spinBox(float64(s.ExecTimeout), 1, 86400)
        parSpin := spinBox(float64(maxInt(s.MaxParallel, 1)), 1, 128)
        retSpin := spinBox(float64(maxInt(s.Retries, 0)), 0, 10)

        grid2.attach(labelNew("Таймаут подключения, с:"), 0, row2, 1, 1)
        grid2.attach(connSpin, 1, row2, 1, 1)
        row2++
        grid2.attach(labelNew("Таймаут команды, с:"), 0, row2, 1, 1)
        grid2.attach(execSpin, 1, row2, 1, 1)
        row2++
        grid2.attach(labelNew("Параллельных потоков:"), 0, row2, 1, 1)
        grid2.attach(parSpin, 1, row2, 1, 1)
        row2++
        grid2.attach(labelNew("Повторов при сбое:"), 0, row2, 1, 1)
        grid2.attach(retSpin, 1, row2, 1, 1)
        row2++

        strictC, _ := gtk.ComboBoxTextNew()
        strictC.AppendText("Спрашивать (log TOFU)")
        strictC.AppendText("Принимать новые (accept-new)")
        strictC.AppendText("Без проверки")
        switch s.StrictHostKey {
        case "accept-new":
                strictC.SetActive(1)
        case "no":
                strictC.SetActive(2)
        default:
                strictC.SetActive(0)
        }
        grid2.attach(labelNew("Проверка ключей хоста:"), 0, row2, 1, 1)
        grid2.attach(strictC, 1, row2, 1, 1)
        row2++

        confC, _ := gtk.CheckButtonNewWithLabel("Подтверждать опасные операции (замена файлов, sed, rollback)")
        confC.SetActive(s.ConfirmDanger)
        grid2.attach(confC, 1, row2, 1, 1)
        row2++

        massSpin := spinBox(float64(maxInt(s.MassConfirmMin, 0)), 0, 1000)
        massSpin.SetTooltipText("От скольких хостов операция считается массовой и требует отдельного подтверждения с галочкой. 0 — выкл. Хосты среды «Продакшен» подтверждаются всегда.")
        grid2.attach(labelNew("Массовое изменение от N хостов (0 — выкл.):"), 0, row2, 1, 1)
        grid2.attach(massSpin, 1, row2, 1, 1)
        row2++
        inner.PackStart(grid2.w, false, false, 4)

        // monitoring & notifications
        grid3 := mkGrid()
        row3 := 0
        addSection(inner, "Мониторинг и уведомления")
        monSpin := spinBox(float64(maxInt(s.MonitorInterval, 1)), 1, 3600)
        grid3.attach(labelNew("Интервал опроса, с:"), 0, row3, 1, 1)
        grid3.attach(monSpin, 1, row3, 1, 1)
        row3++
        notC, _ := gtk.CheckButtonNewWithLabel("Уведомления рабочего стола")
        notC.SetActive(s.Notifications)
        grid3.attach(notC, 1, row3, 1, 1)
        row3++
        inner.PackStart(grid3.w, false, false, 4)

        // webhook + email
        addSection(inner, "Webhook и e-mail о результатах задач")
        weLbl := labelNew("После каждой групповой задачи отправляется событие\n(JSON) на webhook и/или письмо через SMTP.")
        wsc, _ := weLbl.GetStyleContext()
        wsc.AddClass("ramuted")
        weLbl.SetXAlign(0)
        inner.PackStart(weLbl, false, false, 0)
        grid4 := mkGrid()
        row4 := 0
        eHook := entryNew("https://example.com/hook или https://hooks.slack.com/services/…")
        eHook.SetText(s.WebhookURL)
        eHook.SetTooltipText("POST с JSON: {event, task, total, ok, failed, warn, hosts, time, status}")
        btnHookHelp := buttonNew("Что это?")
        btnHookHelp.SetTooltipText("Подробное объяснение: что такое webhook и для чего он нужен")
        btnHookHelp.Connect("clicked", func() {
                infoDialog(app.window, "Webhook URL — это адрес в интернете, куда программа отправляет HTTP POST с JSON-событием после каждой групповой задачи.\n\n"+
                        "Для чего нужен:\n"+
                        "• Slack / Mattermost — уведомление команды в чат:\n    https://hooks.slack.com/services/…\n"+
                        "• Telegram-бот (через bridge), Zabbix, Grafana OnCall;\n"+
                        "• собственный сервис (скрипт на сервере) — можно реагировать\n    на сбой автоматически: перезапустить службу, отправить СМС.\n\n"+
                        "Как работает: RemoteAdmin делает POST на указанный URL с телом\n"+
                        "{event: \"task.finished\", task: имя, ok: N, failed: N, warn: N,\n  hosts: [...], status: \"ok|warn|fail\", time: \"…\"}.\n"+
                        "Заголовки: X-RemoteAdmin-Event и X-RemoteAdmin-Status.\n\n"+
                        "Получатель (ваш сервис или чат-бот) разбирает JSON и решает сам,\nчто с ним делать. Кнопка «Проверить webhook» шлёт тестовое событие.")
        })
        hookRow := boxNew(gtk.ORIENTATION_HORIZONTAL, 6)
        hookRow.PackStart(eHook, true, true, 0)
        hookRow.PackStart(btnHookHelp, false, false, 0)
        grid4.attach(labelNew("Webhook URL:"), 0, row4, 1, 1)
        grid4.attach(hookRow, 1, row4, 1, 1)
        row4++

        failOnlyC, _ := gtk.CheckButtonNewWithLabel("Отправлять только при ошибках/предупреждениях")
        failOnlyC.SetActive(s.NotifyFailOnly)
        grid4.attach(failOnlyC, 1, row4, 1, 1)
        row4++

        eSMTP := entryNew("smtp.yandex.ru:465")
        eSMTP.SetText(s.EmailSMTP)
        eSMTP.SetTooltipText("Хост:порт. Порт 465 — TLS сразу (как Evolution «SSL/TLS»),\n587 — STARTTLS. Порт определяется автоматически.")
        grid4.attach(labelNew("SMTP-сервер:"), 0, row4, 1, 1)
        grid4.attach(eSMTP, 1, row4, 1, 1)
        row4++
        sslC, _ := gtk.CheckButtonNewWithLabel("TLS сразу (порт 465); снять — STARTTLS (587/25)\nАвто: порт 465 всегда включает TLS сам")
        sslC.SetActive(s.EmailSSL)
        grid4.attach(sslC, 1, row4, 1, 1)
        row4++
        // v1.15.0: корпоративные SMTP (например smtp.vkm.vtg.gazprom.ru) отдают
        // сертификат, подписанный внутренним УЦ — проверка Go падает с
        // «x509: certificate signed by unknown authority» и письмо не уходит.
        noVerifyC, _ := gtk.CheckButtonNewWithLabel("Не проверять TLS-сертификат сервера (корпоративные УЦ, самоподписанные)")
        noVerifyC.SetActive(s.EmailNoVerify)
        noVerifyC.SetTooltipText("Шифрование остаётся. Отключается только проверка цепочки сертификатов —\nнужно для внутренних почтовых серверов с собственным УЦ (ошибка x509: unknown authority).")
        grid4.attach(noVerifyC, 1, row4, 1, 1)
        row4++
        eUser := entryNew("user@example.ru")
        eUser.SetText(s.EmailUser)
        grid4.attach(labelNew("Логин SMTP:"), 0, row4, 1, 1)
        grid4.attach(eUser, 1, row4, 1, 1)
        row4++
        ePass := entryNew("пароль приложения")
        ePass.SetVisibility(false)
        // v1.18.0: если сохранённый пароль не расшифровался (ключ машины
        // поменялся) — поле остаётся ПУСТЫМ (а не с шифротекстом), а в
        // журнале появляется предупреждение; пользователь вводит пароль
        // заново и «Применить» — пароль сохраняется новым шифрованием.
        ePass.SetText(store.EmailPass())
        ePass.SetTooltipText("«Пароль приложения» почты (Mail.ru/Yandex: в настройках почты → Пароли приложений).\nЕсли поле пусто, а пароль раньше был — он не расшифровался (изменился ключ машины): введите заново и «Применить».")
        grid4.attach(labelNew("Пароль SMTP:"), 0, row4, 1, 1)
        grid4.attach(ePass, 1, row4, 1, 1)
        row4++
        eFrom := entryNew("RemoteAdmin <user@example.ru>")
        eFrom.SetText(s.EmailFrom)
        grid4.attach(labelNew("От кого:"), 0, row4, 1, 1)
        grid4.attach(eFrom, 1, row4, 1, 1)
        row4++
        eTo := entryNew("admin@example.ru")
        eTo.SetText(s.EmailTo)
        grid4.attach(labelNew("Кому:"), 0, row4, 1, 1)
        grid4.attach(eTo, 1, row4, 1, 1)
        row4++
        testRow := boxNew(gtk.ORIENTATION_HORIZONTAL, 6)
        btnTestHook := buttonNew("Проверить webhook")
        btnTestHook.Connect("clicked", func() {
                if err := testWebhookURL(entText(eHook)); err != nil {
                        errDialog(app.window, "Webhook: "+err.Error())
                } else {
                        infoDialog(app.window, "Тестовое событие отправлено — проверьте приёмник")
                }
        })
        btnTestMail := buttonNew("Проверить e-mail")
        testStatus := labelNew("")
        addClass(testStatus, "ramuted")
        testStatus.SetXAlign(0)
        btnTestMail.Connect("clicked", func() {
                addr := entText(eSMTP)
                user := entText(eUser)
                pass := entText(ePass)
                from := entText(eFrom)
                to := entText(eTo)
                useSSL := sslC.GetActive()
                noVerify := noVerifyC.GetActive()
                btnTestMail.SetSensitive(false)
                testStatus.SetText("Отправка тестового письма…")
                go func() {
                        err := testEmailNow(addr, user, pass, from, to, useSSL, noVerify)
                        glibIdle(func() {
                                btnTestMail.SetSensitive(true)
                                if err != nil {
                                        testStatus.SetText("Ошибка: " + err.Error())
                                        hint := "Подсказка: порт 465 — TLS сразу (Mail.ru, Yandex), 587 — STARTTLS.\nДля Mail.ru/Yandex используйте «пароль приложения», а не пароль почты."
                                        if strings.Contains(err.Error(), "x509") || strings.Contains(err.Error(), "unknown authority") || strings.Contains(err.Error(), "сертификат") {
                                                hint = "Сертификат сервера подписан внутренним/самоподписанным УЦ.\nВключите галку «Не проверять TLS-сертификат сервера» и повторите."
                                        }
                                        errDialog(app.window, "E-mail: "+err.Error()+"\n\n"+hint)
                                } else {
                                        testStatus.SetText("Отправлено на " + to)
                                        infoDialog(app.window, "Тестовое письмо отправлено на "+to+"\nЕсли письма нет — проверьте папку «Спам» и адрес «От кого».")
                                }
                        })
                }()
        })
        testRow.PackStart(btnTestHook, false, false, 0)
        testRow.PackStart(btnTestMail, false, false, 0)
        grid4.attach(labelNew(""), 0, row4, 1, 1)
        grid4.attach(testRow, 1, row4, 1, 1)
        row4++
        grid4.attach(testStatus, 1, row4, 1, 1)
        row4++
        inner.PackStart(grid4.w, false, false, 4)

        // v1.16.0: события для e-mail — какие задачи шлют письма
        addSection(inner, "События для e-mail (v1.16.0)")
        evLbl := labelNew("Выберите, при каких событиях отправлять письма на адрес выше.\nВ письме — логотип программы, цветной статус и таблица результатов;\nв теме письма — задача, хосты и время.")
        evsc, _ := evLbl.GetStyleContext()
        evsc.AddClass("ramuted")
        evLbl.SetXAlign(0)
        evLbl.SetLineWrap(true)
        inner.PackStart(evLbl, false, false, 0)
        grid5 := mkGrid()
        row5 := 0
        mkEvC := func(label, tip string, val bool) *gtk.CheckButton {
                c, _ := gtk.CheckButtonNewWithLabel(label)
                c.SetActive(val)
                if tip != "" {
                        c.SetTooltipText(tip)
                }
                grid5.attach(c, 1, row5, 1, 1)
                row5++
                return c
        }
        onSchedC := mkEvC("Задачи планировщика (по расписанию)",
                "Письмо после каждой задачи, запущенной планировщиком", s.EmailOnScheduler)
        onPlayC := mkEvC("Ручные запуски (плейбук, шаблоны, действия)",
                "Письмо после каждой групповой задачи, запущенной вручную", s.EmailOnPlaybook)
        onChainC := mkEvC("Сценарии",
                "Письмо с итогом сценария (все шаги / ошибки / откат)", s.EmailOnChains)
        onDiskC := mkEvC("Диск переполняется (алерты мониторинга)",
                "Письмо, когда занятость диска превысит порог ниже.\nНе чаще одного письма в 6 часов на условие, чтобы не завалить ящик.", s.EmailOnDisk)
        diskThrSpin, _ := gtk.SpinButtonNewWithRange(50, 99, 1)
        thr := s.EmailDiskThr
        if thr <= 0 {
                thr = 90
        }
        diskThrSpin.SetValue(float64(thr))
        diskThrSpin.SetTooltipText("Порог занятости диска в процентах для письма-алерта (по умолчанию 90)")
        grid5.attach(labelNew("Порог диска, %:"), 0, row5, 1, 1)
        grid5.attach(diskThrSpin, 1, row5, 1, 1)
        row5++
        digestC, _ := gtk.CheckButtonNewWithLabel("Ежедневная сводка («Сегодня все отлично» или список проблем)")
        digestC.SetActive(s.EmailDigest)
        digestC.SetTooltipText("Раз в сутки в указанное время: сводка задач за день из аудита.\nЕсли проблем нет — короткое «Сегодня все отлично».")
        grid5.attach(digestC, 1, row5, 1, 1)
        row5++
        digestE := entryNew("08:00")
        if s.EmailDigestTime != "" {
                digestE.SetText(s.EmailDigestTime)
        }
        digestE.SetTooltipText("Время ежедневной сводки в формате ЧЧ:ММ (например 08:00)")
        grid5.attach(labelNew("Время сводки:"), 0, row5, 1, 1)
        grid5.attach(digestE, 1, row5, 1, 1)
        row5++
        htmlC, _ := gtk.CheckButtonNewWithLabel("Красивые письма: логотип и HTML-оформление (снять — простой текст)")
        htmlC.SetActive(s.EmailHTML)
        grid5.attach(htmlC, 1, row5, 1, 1)
        row5++
        btnTestStyled := buttonNew("Проверить e-mail (с логотипом)")
        btnTestStyled.SetTooltipText("Отправить демонстрационное письмо в новом оформлении:\nлоготип, статус, таблица результатов.\nv1.18.0: используются значения из полей выше (без «Применить»)")
        btnTestStyled.Connect("clicked", func() {
                // v1.18.0: живые значения полей диалога, а не сохранённые —
                // раньше тест шёл с паролем из хранилища и падал
                // «AUTH: сервер отклонил логин/пароль» при исправленных полях.
                addr := entText(eSMTP)
                user := entText(eUser)
                pass := entText(ePass)
                from := entText(eFrom)
                to := entText(eTo)
                useSSL := sslC.GetActive()
                noVerify := noVerifyC.GetActive()
                useHTML := htmlC.GetActive()
                btnTestStyled.SetSensitive(false)
                go func() {
                        err := testEmailStyled(addr, user, pass, from, to, useSSL, noVerify, useHTML)
                        glibIdle(func() {
                                btnTestStyled.SetSensitive(true)
                                if err != nil {
                                        hint := "Подсказка: проверьте поля сервера/логина/пароля выше.\nДля Mail.ru/Yandex нужен «пароль приложения»."
                                        if strings.Contains(err.Error(), "пароль SMTP пуст") {
                                                hint = "Пароль в поле «Пароль SMTP» пуст — введите «пароль приложения» и повторите.\nЧтобы сохранить пароль на будущее, нажмите «Применить»."
                                        } else if strings.Contains(err.Error(), "x509") || strings.Contains(err.Error(), "unknown authority") || strings.Contains(err.Error(), "сертификат") {
                                                hint = "Сертификат сервера подписан внутренним/самоподписанным УЦ.\nВключите галку «Не проверять TLS-сертификат сервера» и повторите."
                                        }
                                        errDialog(app.window, "E-mail: "+err.Error()+"\n\n"+hint)
                                } else {
                                        infoDialog(app.window, "Письмо с логотипом отправлено на "+to+"\nпроверьте ящик (и «Спам»).")
                                }
                        })
                }()
        })
        grid5.attach(labelNew(""), 0, row5, 1, 1)
        grid5.attach(btnTestStyled, 1, row5, 1, 1)
        row5++
        inner.PackStart(grid5.w, false, false, 4)

        // v1.16.0: REST API — мониторинг и журнал в браузере
        addSection(inner, "REST API (мониторинг и журнал в браузере)")
        apiLbl := labelNew("Локальный веб-сервер: страница мониторинга и журнал открываются браузером\nпо адресу http://127.0.0.1:ПОРТ/ (JSON: /api/status, /api/hosts, /api/monitor, /api/journal).\nРаботает и в фоне (--scheduler-daemon). По умолчанию слушает только 127.0.0.1.")
        apisc, _ := apiLbl.GetStyleContext()
        apisc.AddClass("ramuted")
        apiLbl.SetXAlign(0)
        apiLbl.SetLineWrap(true)
        inner.PackStart(apiLbl, false, false, 0)
        grid6 := mkGrid()
        row6 := 0
        apiC, _ := gtk.CheckButtonNewWithLabel("Включить REST API")
        apiC.SetActive(s.APIEnabled)
        grid6.attach(apiC, 1, row6, 1, 1)
        row6++
        apiPortSpin, _ := gtk.SpinButtonNewWithRange(1024, 65535, 1)
        apiPort := s.APIPort
        if apiPort <= 0 {
                apiPort = 8087
        }
        apiPortSpin.SetValue(float64(apiPort))
        apiPortSpin.SetTooltipText("Порт REST API (по умолчанию 8087)")
        grid6.attach(labelNew("Порт:"), 0, row6, 1, 1)
        grid6.attach(apiPortSpin, 1, row6, 1, 1)
        row6++
        apiHostE := entryNew("127.0.0.1")
        if s.APIHost != "" {
                apiHostE.SetText(s.APIHost)
        }
        apiHostE.SetTooltipText("Адрес привязки: 127.0.0.1 — только этот компьютер (безопасно);\n0.0.0.0 — доступ с других машин сети (только в доверенной сети!)")
        grid6.attach(labelNew("Слушать на:"), 0, row6, 1, 1)
        grid6.attach(apiHostE, 1, row6, 1, 1)
        row6++
        apiBtnRow := boxNew(gtk.ORIENTATION_HORIZONTAL, 6)
        apiOpenBtn := buttonNew("Открыть в браузере")
        apiOpenBtn.SetTooltipText("Запустить браузер с адресом мониторинга")
        apiOpenBtn.Connect("clicked", func() {
                url := fmt.Sprintf("http://127.0.0.1:%d/", int(apiPortSpin.GetValue()))
                if err := exec.Command("xdg-open", url).Start(); err != nil {
                        infoDialog(app.window, "Откройте в браузере: "+url)
                }
        })
        apiBtnRow.PackStart(apiOpenBtn, false, false, 0)
        grid6.attach(labelNew(""), 0, row6, 1, 1)
        grid6.attach(apiBtnRow, 1, row6, 1, 1)
        row6++
        inner.PackStart(grid6.w, false, false, 4)

        // мастер-пароль
        addSection(inner, "Шифрование хранилища (state.json)")
        mpLbl := labelNew(masterStatusText())
        msc, _ := mpLbl.GetStyleContext()
        msc.AddClass("ramuted")
        mpLbl.SetXAlign(0)
        mpLbl.SetLineWrap(true)
        inner.PackStart(mpLbl, false, false, 0)
        mpRow := boxNew(gtk.ORIENTATION_HORIZONTAL, 6)
        btnMpOn := buttonNew("Включить мастер-пароль…")
        btnMpOn.SetTooltipText("Весь state.json шифруется AES-256-GCM ключом из пароля (scrypt); пароль спрашивается при каждом запуске")
        btnMpOn.Connect("clicked", func() {
                promptMasterEnable()
                mpLbl.SetText(masterStatusText())
        })
        btnMpOff := buttonNew("Выключить…")
        btnMpOff.Connect("clicked", func() {
                promptMasterDisable()
                mpLbl.SetText(masterStatusText())
        })
        mpRow.PackStart(btnMpOn, false, false, 0)
        mpRow.PackStart(btnMpOff, false, false, 0)
        inner.PackStart(mpRow, false, false, 2)

        // known hosts manager
        addSection(inner, "Ключи хостов (known_hosts)")
        khLabel := labelNew(knownHostsSummary())
        khsc, _ := khLabel.GetStyleContext()
        khsc.AddClass("ramuted")
        khLabel.SetXAlign(0)
        inner.PackStart(khLabel, false, false, 0)
        khRow := boxNew(gtk.ORIENTATION_HORIZONTAL, 4)
        btnKh := buttonNew("Управление ключами")
        btnKh.Connect("clicked", func() {
                showKnownHostsDialog()
                khLabel.SetText(knownHostsSummary())
        })
        btnKhReset := buttonNew("Сбросить все ключи")
        btnKhReset.GetStyleContext()
        btnKhReset.Connect("clicked", func() {
                if confirmDialog(app.window, "Удалить ВСЕ сохранённые ключи хостов?\nПри следующем подключении ключи будут приняты заново.") {
                        _ = os.Remove(knownHostsPath())
                        initKnownHosts()
                        khLabel.SetText(knownHostsSummary())
                        logf("warn", "♻ Все ключи хостов сброшены")
                }
        })
        khRow.PackStart(btnKh, false, false, 0)
        khRow.PackStart(btnKhReset, false, false, 0)
        inner.PackStart(khRow, false, false, 2)

        // прокрутка: всё содержимое внутри ScrolledWindow, диалог фиксированной
        // высоты — низ всегда доступен, даже на маленьких экранах
        sc, err2 := gtk.ScrolledWindowNew(nil, nil)
        if err2 == nil && sc != nil {
                sc.SetPolicy(gtk.POLICY_NEVER, gtk.POLICY_AUTOMATIC)
                sc.Add(inner)
                cbox, _ := d.GetContentArea()
                cbox.PackStart(sc, true, true, 0)
                cbox.ShowAll() // NB: показать контейнер вместе со ScrolledWindow
        } else {
                cbox, _ := d.GetContentArea()
                cbox.PackStart(inner, true, true, 0)
                cbox.ShowAll()
        }

        if d.Run() == gtk.RESPONSE_ACCEPT {
                if ti := themeC.GetActive(); ti >= 0 && ti < len(themeList) {
                        s.Theme = themeList[ti].id
                }
                s.Opacity = scale.GetValue() / 100
                s.ConnectTimeout = int(connSpin.GetValue())
                s.ExecTimeout = int(execSpin.GetValue())
                s.MaxParallel = int(parSpin.GetValue())
                s.Retries = int(retSpin.GetValue())
                s.StrictHostKey = map[int]string{0: "ask", 1: "accept-new", 2: "no"}[strictC.GetActive()]
                s.ConfirmDanger = confC.GetActive()
                s.MassConfirmMin = int(massSpin.GetValue())
                s.MonitorInterval = int(monSpin.GetValue())
                s.Notifications = notC.GetActive()
                s.WebhookURL = strings.TrimSpace(entText(eHook))
                s.NotifyFailOnly = failOnlyC.GetActive()
                s.EmailSMTP = strings.TrimSpace(entText(eSMTP))
                s.EmailSSL = sslC.GetActive()
                s.EmailNoVerify = noVerifyC.GetActive()
                s.EmailUser = strings.TrimSpace(entText(eUser))
                s.EmailFrom = strings.TrimSpace(entText(eFrom))
                s.EmailTo = strings.TrimSpace(entText(eTo))
                s.EmailOnScheduler = onSchedC.GetActive()
                s.EmailOnPlaybook = onPlayC.GetActive()
                s.EmailOnChains = onChainC.GetActive()
                s.EmailOnDisk = onDiskC.GetActive()
                s.EmailDiskThr = int(diskThrSpin.GetValue())
                s.EmailDigest = digestC.GetActive()
                s.EmailDigestTime = strings.TrimSpace(entText(digestE))
                s.EmailHTML = htmlC.GetActive()
                s.APIEnabled = apiC.GetActive()
                s.APIPort = int(apiPortSpin.GetValue())
                s.APIHost = strings.TrimSpace(entText(apiHostE))
                store.SetEmailPass(entText(ePass))
                store.State.Settings = s
                _ = store.Save()
                restartRestAPI() // v1.16.0: применить параметры API (вкл/выкл, порт, адрес)
                applyTheme(app.window)
                // force repaint of window background
                app.window.QueueDraw()
                logf("ok", "⚙ Настройки применены (тема: %s, прозрачность %.0f%%, потоков %d)",
                        s.Theme, s.Opacity*100, s.MaxParallel)
        }
}

func addSection(box *gtk.Box, title string) {
        sep, _ := gtk.SeparatorNew(gtk.ORIENTATION_HORIZONTAL)
        l := labelNew(title)
        sc, _ := l.GetStyleContext()
        sc.AddClass("ratitle")
        l.SetXAlign(0)
        box.PackStart(sep, false, false, 2)
        box.PackStart(l, false, false, 2)
}

func spinBox(val, min, max float64) *gtk.SpinButton {
        sp, _ := gtk.SpinButtonNewWithRange(min, max, 1)
        sp.SetValue(val)
        return sp
}

func knownHostsSummary() string {
        if kh == nil {
                return "Ключей: 0"
        }
        kh.mu.Lock()
        defer kh.mu.Unlock()
        return fmt.Sprintf("Сохранено ключей: %d (%s)", len(kh.hosts), knownHostsPath())
}

// showKnownHostsDialog lists stored host keys with delete option.
func showKnownHostsDialog() {
        d, err := gtk.DialogNewWithButtons(
                "Ключи хостов", app.window, gtk.DIALOG_MODAL,
                []interface{}{"Удалить выбранные", gtk.RESPONSE_ACCEPT},
                []interface{}{"Закрыть", gtk.RESPONSE_CLOSE},
        )
        if err != nil {
                return
        }
        defer d.Destroy()
        d.SetDefaultSize(560, 420)
        box, _ := d.GetContentArea()

        tv, st := makeTree([]string{"Хост", "Отпечаток"}, []glib.Type{glib.TYPE_STRING, glib.TYPE_STRING})
        sel, _ := tv.GetSelection()
        sel.SetMode(gtk.SELECTION_MULTIPLE)
        kh.mu.Lock()
        hostsList := make([]string, 0, len(kh.hosts))
        for h := range kh.hosts {
                hostsList = append(hostsList, h)
        }
        kh.mu.Unlock()
        for _, h := range hostsList {
                iter := st.Append()
                _ = st.Set(iter, []int{0, 1}, []interface{}{h, kh.hosts[h]})
        }
        sc := scrolled(tv, 0)
        sc.SetVExpand(true)
        box.PackStart(sc, true, true, 4)
        box.ShowAll()

        if d.Run() == gtk.RESPONSE_ACCEPT {
                // collect selected rows, rewrite file
                var selected []string
                if mI, err := tv.GetModel(); err == nil {
                        if m, ok2 := anyTreeModel(mI); ok2 {
                                iter, ok3 := m.GetIterFirst()
                                for ok3 {
                                        if sel.IterIsSelected(iter) {
                                                selected = append(selected, iterGetString(m, iter, 0))
                                        }
                                        ok3 = m.IterNext(iter)
                                }
                        }
                }
                removeHostKeys(selected)
                initKnownHosts()
                logf("ok", "🗝 Удалено ключей: %d", len(selected))
        }
}

// removeHostKeys rewrites the app known_hosts without given hosts.
func removeHostKeys(hosts []string) {
        data, err := os.ReadFile(knownHostsPath())
        if err != nil {
                return
        }
        var out []string
        for _, line := range strings.Split(string(data), "\n") {
                l := strings.TrimSpace(line)
                if l == "" {
                        continue
                }
                fields := strings.Fields(l)
                if len(fields) < 3 {
                        continue
                }
                hostPart := fields[0]
                drop := false
                if strings.HasPrefix(hostPart, "|1|") {
                        parts := strings.Split(hostPart, "|")
                        if len(parts) == 4 {
                                for _, h := range hosts {
                                        if hostMatchesHashed(h, parts[2], parts[3]) {
                                                drop = true
                                                break
                                        }
                                }
                        }
                } else {
                        norm := normalizeHostPattern(hostPart)
                        for _, h := range hosts {
                                if norm == h || norm == h+":22" {
                                        drop = true
                                        break
                                }
                        }
                }
                if !drop {
                        out = append(out, l)
                }
        }
        _ = os.WriteFile(knownHostsPath(), []byte(strings.Join(out, "\n")+"\n"), 0600)
}

func hostMatchesHashed(hostname, saltB64, hashB64 string) bool {
        salt, e1 := base64Decode(saltB64)
        want, e2 := base64Decode(hashB64)
        if e1 != nil || e2 != nil {
                return false
        }
        got := sha1Hash(append(append([]byte{}, salt...), []byte(hostname)...))
        return string(got) == string(want)
}

func base64Decode(s string) ([]byte, error) {
        return base64Std.DecodeString(s)
}

// apply settings on start
var _ = filepath.Join
var _ = glib.TimeoutAdd
