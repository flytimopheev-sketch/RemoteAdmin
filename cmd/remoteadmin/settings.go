package main

import (
	crand "crypto/rand"
	base64std "encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"
)

var base64Std = base64std.StdEncoding

// (autotest hooks live in dialogs.go: registerModal/unregisterModal)

// showSettingsDialog — все настройки программы, разделённые по ГРУППАМ
// (v1.21.0, просьба: «в настройках сделать разделение по группам, а то все
// в куче»). Слева — список разделов (GtkStackSidebar), справа — содержимое
// выбранной группы: Внешний вид, SSH и выполнение, Мониторинг, Webhook и
// e-mail, REST API и localhost, Безопасность. Каждая группа прокручивается
// независимо, ничего не уходит за пределы экрана.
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
	d.SetDefaultSize(800, 560)

	hbox := boxNew(gtk.ORIENTATION_HORIZONTAL, 0)

	sidebar, serr := gtk.StackSidebarNew()
	if serr != nil {
		return
	}
	sidebar.SetSizeRequest(180, -1)
	hbox.PackStart(sidebar, false, false, 0)

	vsep, _ := gtk.SeparatorNew(gtk.ORIENTATION_VERTICAL)
	hbox.PackStart(vsep, false, false, 0)

	stack, stkerr := gtk.StackNew()
	if stkerr != nil {
		return
	}
	stack.SetTransitionType(gtk.STACK_TRANSITION_TYPE_SLIDE_LEFT_RIGHT)
	sidebar.SetStack(stack)
	hbox.PackStart(stack, true, true, 0)

	// ---------- страница: Внешний вид ----------
	look := boxNew(gtk.ORIENTATION_VERTICAL, 2)
	look.SetMarginStart(12)
	look.SetMarginEnd(12)
	look.SetMarginTop(8)
	look.SetMarginBottom(8)

	grid := mkGrid()
	row := 0

	addSection(look, "Тема и прозрачность")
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
	look.PackStart(grid.w, false, false, 4)

	// ---------- страница: SSH и выполнение ----------
	sshPage := boxNew(gtk.ORIENTATION_VERTICAL, 2)
	sshPage.SetMarginStart(12)
	sshPage.SetMarginEnd(12)
	sshPage.SetMarginTop(8)
	sshPage.SetMarginBottom(8)

	grid2 := mkGrid()
	row2 := 0
	addSection(sshPage, "Подключение и выполнение команд")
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
	sshPage.PackStart(grid2.w, false, false, 4)

	// ---------- страница: Администрирование (v1.24.0, пункт 1 remote.txt) ----------
	// Логин, пароли root/ключа и SSH-ключ убраны с главного экрана
	// («чтобы не светился на экране») и собраны здесь. Значения те же,
	// что и раньше: store.State.Username/Password/RootPass/KeyPath/UseRoot.
	adminPage := boxNew(gtk.ORIENTATION_VERTICAL, 2)
	adminPage.SetMarginStart(12)
	adminPage.SetMarginEnd(12)
	adminPage.SetMarginTop(8)
	adminPage.SetMarginBottom(8)

	addSection(adminPage, "Доступ к хостам (SSH)")
	adminIntro := labelNew("Эти данные раньше показывались на вкладке «Хосты». Теперь они собраны здесь — " +
		"на главном экране больше не видно логинов, паролей и ключей. Значения применяются ко всем " +
		"подключениям: терминалы, SFTP, команды, сценарии.")
	aisc, _ := adminIntro.GetStyleContext()
	aisc.AddClass("ramuted")
	adminIntro.SetXAlign(0)
	adminIntro.SetLineWrap(true)
	adminPage.PackStart(adminIntro, false, false, 0)

	adGrid := mkGrid()
	adGrid.w.SetRowSpacing(7)
	adGrid.w.SetColumnSpacing(8)
	adLbl := func(text string) *gtk.Label {
		l := labelNew(text)
		l.SetXAlign(1)
		return l
	}
	adUserE, _ := gtk.EntryNew()
	adUserE.SetWidthChars(24)
	adUserE.SetPlaceholderText("Пользователь SSH")
	adPassE, _ := gtk.EntryNew()
	adPassE.SetWidthChars(24)
	adPassE.SetPlaceholderText("Пароль")
	adPassE.SetVisibility(false)
	adRootE, _ := gtk.EntryNew()
	adRootE.SetWidthChars(24)
	adRootE.SetPlaceholderText("Пароль root")
	adRootE.SetVisibility(false)
	adUseRootC, _ := gtk.CheckButtonNewWithLabel("Повышать до root (su)")
	adUseRootC.SetActive(store.State.UseRoot)
	adKeyE, _ := gtk.EntryNew()
	adKeyE.SetWidthChars(22)
	adKeyE.SetPlaceholderText("Путь к SSH-ключу (опц.)")
	adKeyPassE, _ := gtk.EntryNew()
	adKeyPassE.SetWidthChars(22)
	adKeyPassE.SetPlaceholderText("Пароль ключа")
	adKeyPassE.SetVisibility(false)

	arow := 0
	adGrid.attach(adLbl("Логин:"), 0, arow, 1, 1)
	adGrid.attach(adUserE, 1, arow, 1, 1)
	arow++
	adGrid.attach(adLbl("Пароль:"), 0, arow, 1, 1)
	adPassRow := boxNew(gtk.ORIENTATION_HORIZONTAL, 4)
	adPassRow.PackStart(adPassE, true, true, 0)
	adPassRow.PackStart(mkEyeButton(adPassE), false, false, 0)
	adGrid.attach(adPassRow, 1, arow, 1, 1)
	arow++
	adGrid.attach(adLbl(""), 0, arow, 1, 1)
	adGrid.attach(adUseRootC, 1, arow, 1, 1)
	arow++
	adGrid.attach(adLbl("Пароль root:"), 0, arow, 1, 1)
	adRootRow := boxNew(gtk.ORIENTATION_HORIZONTAL, 4)
	adRootRow.PackStart(adRootE, true, true, 0)
	adRootRow.PackStart(mkEyeButton(adRootE), false, false, 0)
	adGrid.attach(adRootRow, 1, arow, 1, 1)
	arow++
	adGrid.attach(adLbl("Ключ:"), 0, arow, 1, 1)
	adKeyRow := boxNew(gtk.ORIENTATION_HORIZONTAL, 4)
	adKeyRow.PackStart(adKeyE, true, true, 0)
	adKeyBrowse := buttonNew("Обзор…")
	adKeyBrowse.SetTooltipText("Выбрать файл приватного SSH-ключа (обычно ~/.ssh/id_ed25519 или ~/.ssh/id_rsa)")
	adKeyBrowse.SetHExpand(false)
	adKeyBrowse.Connect("clicked", func() {
		fn := fileChooser(app.window, "Выберите приватный SSH-ключ", gtk.FILE_CHOOSER_ACTION_OPEN, "")
		if fn != "" {
			adKeyE.SetText(fn)
		}
	})
	adKeyRow.PackStart(adKeyBrowse, false, false, 0)
	adGrid.attach(adKeyRow, 1, arow, 1, 1)
	arow++
	adGrid.attach(adLbl("Пароль ключа:"), 0, arow, 1, 1)
	adKeyPassRow := boxNew(gtk.ORIENTATION_HORIZONTAL, 4)
	adKeyPassRow.PackStart(adKeyPassE, true, true, 0)
	adKeyPassRow.PackStart(mkEyeButton(adKeyPassE), false, false, 0)
	adGrid.attach(adKeyPassRow, 1, arow, 1, 1)
	arow++

	credHint := labelNew("Пароли хранятся только на этом компьютере — зашифрованные AES-256-GCM в state.json. На хосты передаются только по SSH при подключении.")
	addClass(credHint, "ramuted")
	credHint.SetLineWrap(true)
	credHint.SetXAlign(0)
	adGrid.attach(credHint, 0, arow, 2, 1)
	adminPage.PackStart(adGrid.w, false, false, 4)

	// сохранение: отдельная кнопка И «Применить» диалога — оба пути
	// используют одни и те же значения из полей этой страницы
	adSaveRow := boxNew(gtk.ORIENTATION_HORIZONTAL, 6)
	adSaveBtn := buttonNew("Сохранить доступы")
	addClass(adSaveBtn, "suggested")
	adDirty := labelNew("")
	addClass(adDirty, "dirtyhint")
	adSaveRow.PackStart(adSaveBtn, false, false, 0)
	adSaveRow.PackStart(adDirty, false, false, 0)
	adSaveRow.SetHAlign(gtk.ALIGN_START)
	adminPage.PackStart(adSaveRow, false, false, 2)

	adInit := false
	markAdDirty := func() {
		if adInit {
			adDirty.SetText("● Есть несохранённые изменения")
		}
	}
	adUserE.Connect("changed", markAdDirty)
	adPassE.Connect("changed", markAdDirty)
	adRootE.Connect("changed", markAdDirty)
	adKeyE.Connect("changed", markAdDirty)
	adKeyPassE.Connect("changed", markAdDirty)
	adUseRootC.Connect("toggled", markAdDirty)

	saveAccess := func() {
		store.State.Username = entText(adUserE)
		store.SetPassword(entText(adPassE))
		store.SetRootPassword(entText(adRootE))
		store.State.UseRoot = adUseRootC.GetActive()
		store.State.KeyPath = entText(adKeyE)
		store.SetKeyPassphrase(entText(adKeyPassE))
		_ = store.Save()
		adDirty.SetText("✓ Сохранено " + time.Now().Format("15:04"))
		logf("ok", "💾 Доступы сохранены (пароли зашифрованы AES-GCM)")
	}
	adSaveBtn.Connect("clicked", saveAccess)

	// предзаполнение ПОСЛЕ навешивания changed-обработчиков — при открытии
	// диалога форма не должна помечаться «грязной»
	adUserE.SetText(store.State.Username)
	adKeyE.SetText(store.State.KeyPath)
	adInit = true

	// ---------- страница: Мониторинг ----------
	monPage := boxNew(gtk.ORIENTATION_VERTICAL, 2)
	monPage.SetMarginStart(12)
	monPage.SetMarginEnd(12)
	monPage.SetMarginTop(8)
	monPage.SetMarginBottom(8)

	grid3 := mkGrid()
	row3 := 0
	addSection(monPage, "Мониторинг и уведомления рабочего стола")
	monSpin := spinBox(float64(maxInt(s.MonitorInterval, 1)), 1, 3600)
	grid3.attach(labelNew("Интервал опроса, с:"), 0, row3, 1, 1)
	grid3.attach(monSpin, 1, row3, 1, 1)
	row3++
	notC, _ := gtk.CheckButtonNewWithLabel("Уведомления рабочего стола")
	notC.SetActive(s.Notifications)
	grid3.attach(notC, 1, row3, 1, 1)
	row3++
	monPage.PackStart(grid3.w, false, false, 4)

	// ---------- страница: Webhook и e-mail ----------
	mailPage := boxNew(gtk.ORIENTATION_VERTICAL, 2)
	mailPage.SetMarginStart(12)
	mailPage.SetMarginEnd(12)
	mailPage.SetMarginTop(8)
	mailPage.SetMarginBottom(8)

	addSection(mailPage, "Webhook и e-mail о результатах задач")
	weLbl := labelNew("После каждой групповой задачи отправляется событие\n(JSON) на webhook и/или письмо через SMTP.")
	wsc, _ := weLbl.GetStyleContext()
	wsc.AddClass("ramuted")
	weLbl.SetXAlign(0)
	mailPage.PackStart(weLbl, false, false, 0)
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
	// v1.20.0: файл корпоративного CA — корректная альтернатива снятию проверки
	eCA := entryNew("/etc/pki/ca-trust/source/corporate.pem")
	eCA.SetText(s.EmailCAFile)
	eCA.SetTooltipText("Файл корневого сертификата организации (PEM). Сертификат SMTP-сервера\nбудет проверяться НАСТОЯЩЕЙ проверкой по вашему УЦ — вместо снятия всей проверки.")
	grid4.attach(labelNew("Файл CA (PEM):"), 0, row4, 1, 1)
	grid4.attach(eCA, 1, row4, 1, 1)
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
	// v1.21.0: починено СОХРАНЕНИЕ пароля — раньше он записывался через
	// SetEmailPass, а следом store.State.Settings перезаписывался старой
	// копией из момента открытия диалога: пароль «сбрасывался» после
	// перезапуска (тест-отправка при этом работала — шла из полей).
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
	mailPage.PackStart(grid4.w, false, false, 4)

	// v1.16.0: события для e-mail — какие задачи шлют письма
	addSection(mailPage, "События для e-mail (какие задачи шлют письма)")
	evLbl := labelNew("Выберите, при каких событиях отправлять письма на адрес выше.\nВ письме — логотип программы, цветной статус и таблица результатов;\nв теме письма — задача, хосты и время.")
	evsc, _ := evLbl.GetStyleContext()
	evsc.AddClass("ramuted")
	evLbl.SetXAlign(0)
	evLbl.SetLineWrap(true)
	mailPage.PackStart(evLbl, false, false, 0)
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
	btnTestStyled.SetTooltipText("Отправить демонстрационное письмо в новом оформлении:\nлоготип, статус, таблица результатов.\nИспользуются значения из полей выше (без «Применить»)")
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
	mailPage.PackStart(grid5.w, false, false, 4)

	// ---------- страница: REST API и localhost ----------
	apiPage := boxNew(gtk.ORIENTATION_VERTICAL, 2)
	apiPage.SetMarginStart(12)
	apiPage.SetMarginEnd(12)
	apiPage.SetMarginTop(8)
	apiPage.SetMarginBottom(8)

	addSection(apiPage, "REST API — мониторинг и журнал в браузере")
	apiLbl := labelNew("Локальный веб-сервер: страница мониторинга и журнал открываются браузером\nпо адресу http://127.0.0.1:ПОРТ/ (JSON: /api/status, /api/hosts, /api/monitor, /api/journal).\nПо умолчанию слушает только 127.0.0.1.")
	apisc, _ := apiLbl.GetStyleContext()
	apisc.AddClass("ramuted")
	apiLbl.SetXAlign(0)
	apiLbl.SetLineWrap(true)
	apiPage.PackStart(apiLbl, false, false, 0)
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
	// v1.20.0: токен доступа — при привязке не на 127.0.0.1 API без токена
	// отклоняет запросы (инвентарь/журнал/аудит раньше были открыты всей сети)
	// v1.21.0: токен можно СГЕНЕРИРОВАТЬ кнопкой (просьба: «откуда мне взять
	// токен для REST API, или сгенерировать?»)
	apiTokE := entryNew("")
	apiTokE.SetText(s.APIToken)
	apiTokE.SetTooltipText("Токен доступа к REST API. ОБЯЗАТЕЛЕН при привязке не на 127.0.0.1:\nклиенты передают его через заголовок X-API-Token, ?token= или Authorization: Bearer.\nТот же токен можно задать переменной окружения RA_API_TOKEN.")
	btnTokGen := buttonNew("Сгенерировать")
	btnTokGen.SetTooltipText("Создать новый случайный токен (128 бит) прямо здесь —\nникуда ходить не нужно, ни на каких сайтах получать не надо")
	btnTokGen.Connect("clicked", func() {
		tok, err := generateAPIToken()
		if err != nil {
			errDialog(app.window, "Не удалось сгенерировать токен: "+err.Error())
			return
		}
		apiTokE.SetText(tok)
		logf("ok", "🔑 Сгенерирован новый токен REST API (не забудьте «Применить»)")
	})
	btnTokHelp := buttonNew("Как это работает?")
	btnTokHelp.SetTooltipText("Подробное объяснение: зачем нужен токен и как его использовать")
	btnTokHelp.Connect("clicked", func() {
		infoDialog(app.window, "Токен — это «пароль» для доступа к REST API из сети.\n\n"+
			"Когда он нужен: только если «Слушать на» = 0.0.0.0 (доступ с других машин).\n"+
			"При привязке 127.0.0.1 страница открывается без токена.\n\n"+
			"Откуда взять: нажмите «Сгенерировать» — программа сама создаст\n"+
			"случайный токен (128 бит, как ключи в облаках). Никаких сторонних\n"+
			"сервисов не требуется — токен живёт только в ваших настройках.\n\n"+
			"Как использовать с другой машины:\n"+
			"  curl -H \"X-API-Token: ВАШ_ТОКЕН\" http://АДРЕС:ПОРТ/api/hosts\n"+
			"или ?token=ВАШ_ТОКЕН в адресе, или Authorization: Bearer ВАШ_ТОКЕН.\n\n"+
			"Клиенты (Grafana, Zabbix, свои скрипты) передают токен в заголовке.\n"+
			"Если задан токен, он же работает как переменная окружения RA_API_TOKEN.")
	})
	tokRow := boxNew(gtk.ORIENTATION_HORIZONTAL, 6)
	tokRow.PackStart(apiTokE, true, true, 0)
	tokRow.PackStart(btnTokGen, false, false, 0)
	tokRow.PackStart(btnTokHelp, false, false, 0)
	grid6.attach(labelNew("Токен:"), 0, row6, 1, 1)
	grid6.attach(tokRow, 1, row6, 1, 1)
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

	// v1.21.0: localhost после закрытия окна (просьба: «при закрытии программы
	// localhost не открывается») — фоновый процесс продолжает отдавать дашборд
	addSection(apiPage, "localhost после закрытия программы")
	kaC, _ := gtk.CheckButtonNewWithLabel("Держать localhost работающим после закрытия окна")
	kaC.SetActive(s.DashKeepAlive)
	kaC.SetTooltipText("При закрытии программы запускается лёгкий фоновый процесс, который\nпродолжает отдавать дашборд (мониторинг/журнал) на http://127.0.0.1:ПОРТ/.\nПри повторном запуске GUI фоновый процесс останавливается автоматически.\n\nНе работает при включённом мастер-пароле (фоновый процесс не может\nрасшифровать хранилище без пароля). Расписания в фоне НЕ запускаются.")
	apiPage.PackStart(kaC, false, false, 2)

	// v1.21.0: что показывать на localhost-дашборде (просьба: «в настройках
	// программы можно было выбрать что в localhost показывать»)
	addSection(apiPage, "Что показывать на localhost-дашборде")
	dashHint := labelNew("Отметьте разделы современного дашборда — они будут видны\nв браузере на http://127.0.0.1:ПОРТ/.")
	dhsc, _ := dashHint.GetStyleContext()
	dhsc.AddClass("ramuted")
	dashHint.SetXAlign(0)
	dashHint.SetLineWrap(true)
	apiPage.PackStart(dashHint, false, false, 0)
	dashOv, dashHs, dashJr, dashAu := dashSections()
	dashOvC, _ := gtk.CheckButtonNewWithLabel("Обзор — плитки: хостов, онлайн, средние CPU/RAM, максимальный диск")
	dashOvC.SetActive(dashOv)
	dashHostsC, _ := gtk.CheckButtonNewWithLabel("Хосты — таблица мониторинга (CPU/RAM/диск, ядро, аптайм)")
	dashHostsC.SetActive(dashHs)
	dashJrC, _ := gtk.CheckButtonNewWithLabel("Журнал — последние события программы")
	dashJrC.SetActive(dashJr)
	dashAuC, _ := gtk.CheckButtonNewWithLabel("Аудит — кто, когда и что запускал")
	dashAuC.SetActive(dashAu)
	apiPage.PackStart(dashOvC, false, false, 1)
	apiPage.PackStart(dashHostsC, false, false, 1)
	apiPage.PackStart(dashJrC, false, false, 1)
	apiPage.PackStart(dashAuC, false, false, 1)

	// v1.24.0 (пункт 2 remote.txt): несколько тем localhost-дашборда
	addSection(apiPage, "Тема дашборда")
	themeHint := labelNew("Оформление страницы http://127.0.0.1:ПОРТ/ в браузере: шесть готовых тем —\n" +
		"тёмные («Полночь» по умолчанию, «Океан», «Лес», «Слива», «Графит») и светлая.")
	thsc, _ := themeHint.GetStyleContext()
	thsc.AddClass("ramuted")
	themeHint.SetXAlign(0)
	themeHint.SetLineWrap(true)
	apiPage.PackStart(themeHint, false, false, 0)
	dashThemeC, _ := gtk.ComboBoxTextNew()
	dashThemeActive := 0
	for i, t := range dashThemes {
		dashThemeC.AppendText(t.title)
		if t.id == dashThemeID() {
			dashThemeActive = i
		}
	}
	dashThemeC.SetActive(dashThemeActive)
	themeRow := boxNew(gtk.ORIENTATION_HORIZONTAL, 6)
	themeRow.PackStart(labelNew("Тема:"), false, false, 0)
	themeRow.PackStart(dashThemeC, true, true, 0)
	apiPage.PackStart(themeRow, false, false, 2)

	// ---------- страница: Безопасность ----------
	secPage := boxNew(gtk.ORIENTATION_VERTICAL, 2)
	secPage.SetMarginStart(12)
	secPage.SetMarginEnd(12)
	secPage.SetMarginTop(8)
	secPage.SetMarginBottom(8)

	// мастер-пароль
	addSection(secPage, "Шифрование хранилища (state.json)")
	mpLbl := labelNew(masterStatusText())
	msc, _ := mpLbl.GetStyleContext()
	msc.AddClass("ramuted")
	mpLbl.SetXAlign(0)
	mpLbl.SetLineWrap(true)
	secPage.PackStart(mpLbl, false, false, 0)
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
	secPage.PackStart(mpRow, false, false, 2)

	// known hosts manager
	addSection(secPage, "Ключи хостов (known_hosts)")
	khLabel := labelNew(knownHostsSummary())
	khsc, _ := khLabel.GetStyleContext()
	khsc.AddClass("ramuted")
	khLabel.SetXAlign(0)
	secPage.PackStart(khLabel, false, false, 0)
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
	secPage.PackStart(khRow, false, false, 2)

	// ---------- регистрация страниц ----------
	addSettingsPage(stack, "look", "Внешний вид", look)
	addSettingsPage(stack, "ssh", "SSH и выполнение", sshPage)
	addSettingsPage(stack, "admin", "Администрирование", adminPage)
	addSettingsPage(stack, "mon", "Мониторинг", monPage)
	addSettingsPage(stack, "mail", "Webhook и e-mail", mailPage)
	addSettingsPage(stack, "api", "REST API и localhost", apiPage)
	addSettingsPage(stack, "sec", "Безопасность", secPage)

	cbox, _ := d.GetContentArea()
	cbox.PackStart(hbox, true, true, 0)
	cbox.ShowAll()

	// v1.24.0: тестовый хук для снимков (--shot-dialogs) — RA_SHOT_SETTINGS_PAGE
	// выбирает страницу настроек, чтобы отснять именно её (admin, api, …).
	// Ставится ПОСЛЕ ShowAll: gtk_widget_show_all на GtkStack возвращает
	// видимым первого ребёнка.
	if pg := os.Getenv("RA_SHOT_SETTINGS_PAGE"); pg != "" {
		fmt.Fprintln(os.Stderr, "[shot] settings page =", pg)
		stack.SetVisibleChildName(pg)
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
		s.EmailCAFile = strings.TrimSpace(entText(eCA))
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
		s.APIToken = strings.TrimSpace(entText(apiTokE))
		s.DashOverview = dashOvC.GetActive()
		s.DashHosts = dashHostsC.GetActive()
		s.DashJournal = dashJrC.GetActive()
		s.DashAudit = dashAuC.GetActive()
		s.DashSectionsSet = true
		s.DashKeepAlive = kaC.GetActive()
		// v1.24.0: тема localhost-дашборда
		if ti := dashThemeC.GetActive(); ti >= 0 && ti < len(dashThemes) {
			s.DashTheme = dashThemes[ti].id
		}
		// v1.24.0: доступы со страницы «Администрирование» — при «Применить»
		// тоже сохраняются (кнопка «Сохранить доступы» делает то же сразу)
		store.State.Username = entText(adUserE)
		store.SetPassword(entText(adPassE))
		store.SetRootPassword(entText(adRootE))
		store.State.UseRoot = adUseRootC.GetActive()
		store.State.KeyPath = entText(adKeyE)
		store.SetKeyPassphrase(entText(adKeyPassE))
		// v1.21.0: ПОРЯДОК ИСПРАВЛЕН — сначала перезаписываем Settings
		// значениями из диалога, и только ЗАТЕМ пароль SMTP (раньше было
		// наоборот: свежезаписанный пароль затирался старой копией struct,
		// и после перезапуска «пароль сбрасывался», хотя тест-отправка
		// из полей диалога работала).
		store.State.Settings = s
		store.SetEmailPass(entText(ePass))
		_ = store.Save()
		adDirty.SetText("✓ Сохранено " + time.Now().Format("15:04"))
		if entText(ePass) != "" {
			logf("ok", "🔐 Пароль SMTP сохранён (AES-256-GCM, ключ этой машины)")
		}
		restartRestAPI() // v1.16.0: применить параметры API (вкл/выкл, порт, адрес)
		applyTheme(app.window)
		// force repaint of window background
		app.window.QueueDraw()
		logf("ok", "⚙ Настройки применены (тема: %s, прозрачность %.0f%%, потоков %d)",
			s.Theme, s.Opacity*100, s.MaxParallel)
	}
}

// addSettingsPage — страница настроек внутри GtkStack (v1.21.0): контент
// в собственной прокрутке, заголовок виден в sidebar слева.
func addSettingsPage(stack *gtk.Stack, name, title string, content gtk.IWidget) {
	sc, err := gtk.ScrolledWindowNew(nil, nil)
	if err == nil && sc != nil {
		sc.SetPolicy(gtk.POLICY_NEVER, gtk.POLICY_AUTOMATIC)
		sc.Add(content)
		stack.AddTitled(sc, name, title)
		return
	}
	stack.AddTitled(content, name, title)
}

// generateAPIToken — случайный токен REST API (128 бит, base64url без
// «=/+»: безопасно вставлять в URL и заголовки без экранирования).
func generateAPIToken() (string, error) {
	b := make([]byte, 16)
	if _, err := crand.Read(b); err != nil {
		return "", err
	}
	return base64std.RawURLEncoding.EncodeToString(b), nil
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
	got := khHostHash(salt, hostname) // v1.20.0: HMAC-SHA1, как в OpenSSH
	return string(got) == string(want)
}

func base64Decode(s string) ([]byte, error) {
	return base64Std.DecodeString(s)
}

// apply settings on start
var _ = filepath.Join
var _ = glib.TimeoutAdd
