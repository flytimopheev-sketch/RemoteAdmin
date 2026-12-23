package main

// webpanels.go — вкладка «Веб-панели» (v1.24.0, пункт 3 upload/remote.txt).
//
// Плитки-ссылки на веб-интерфейсы (Grafana, Zabbix, веб-консоли серверов,
// админки, облачные панели). На вкладке одна кнопка «Добавить»; добавленная
// панель появляется плиткой с иконкой ресурса (favicon загружается в фоне
// и кэшируется в configDir/panel_icons). Плитку можно открыть в браузере
// (клик), изменить (кнопка-карандаш в углу плитки или правый клик) и удалить.
//
// Данные хранятся в state.json: WebPanels + PanelPasses (пароли шифруются
// AES-256-GCM, как SSH-пароли).

import (
        crand "crypto/rand"
        "crypto/tls"
        "encoding/hex"
        "fmt"
        "io"
        "net/http"
        "net"
        "net/url"
        "os"
        "os/exec"
        "path/filepath"
        "regexp"
        "sort"
        "strings"
        "time"

        "github.com/gotk3/gotk3/gdk"
        "github.com/gotk3/gotk3/gtk"
        "github.com/gotk3/gotk3/pango"
)

// panelTypes — варианты поля «Тип» (выпадающий список в диалоге).
var panelTypes = []string{
        "Веб-интерфейс",
        "Мониторинг",
        "Админ-панель",
        "Облако и почта",
        "Документация",
        "Другое",
}

// panelIconsDir — каталог кэша иконок веб-панелей.
func panelIconsDir() string {
        d, err := configDir()
        if err != nil {
                return os.TempDir()
        }
        p := filepath.Join(d, "panel_icons")
        _ = os.MkdirAll(p, 0700)
        return p
}

// newPanelID — короткий случайный идентификатор панели (16 hex-символов).
func newPanelID() string {
        b := make([]byte, 8)
        if _, err := crand.Read(b); err != nil {
                return fmt.Sprintf("p%d", time.Now().UnixNano())
        }
        return hex.EncodeToString(b)
}

// normalizePanelURL — если адрес без схемы, добавляем https://.
// Пустая строка возвращается как есть (проверка обязательности отдельно).
func normalizePanelURL(s string) string {
        s = strings.TrimSpace(s)
        if s == "" {
                return ""
        }
        if !strings.Contains(s, "://") {
                s = "https://" + s
        }
        return s
}

// panelOrigin — схема://хост:порт из адреса (для подбора favicon).
func panelOrigin(u string) string {
        p, err := url.Parse(u)
        if err != nil || p.Host == "" {
                return ""
        }
        return p.Scheme + "://" + p.Host
}

// indexOfType — позиция строки в срезе (или -1).
func indexOfType(list []string, s string) int {
        for i, v := range list {
                if v == s {
                        return i
                }
        }
        return -1
}

// ---------- UI ----------

// PanelsUI — страница «Веб-панели».
type PanelsUI struct {
        widget    *gtk.Box
        cardFrame *gtk.Frame // карточка «Панели» — скрывается, когда панелей нет
        sections  *gtk.Box   // контейнер секций-групп (перестраивается в refresh)
        emptyCard *gtk.Frame
}

// newPanelsUI строит страницу: интро-карточка, ряд с единственной кнопкой
// «Добавить» и область плиток, разбитых на группы.
func newPanelsUI() *PanelsUI {
        u := &PanelsUI{}
        root := boxNew(gtk.ORIENTATION_VERTICAL, 6)

        // интро — что это за вкладка (в стиле остальных страниц)
        introCard, introBox := cardBox("")
        intro := labelNew("Веб-панели — плитки быстрого доступа к веб-интерфейсам: Grafana и Zabbix, " +
                "веб-консоли серверов, админки, облачные панели. Клик по плитке открывает ресурс в браузере, " +
                "кнопка-карандаш в углу плитки (или правый клик) — изменить, правый клик — открыть/изменить/удалить. " +
                "Если у ресурса есть иконка — она загружается автоматически и показывает логотип.")
        intro.SetLineWrap(true)
        intro.SetXAlign(0)
        isc, _ := intro.GetStyleContext()
        isc.AddClass("ramuted")
        introBox.PackStart(intro, false, false, 0)
        root.PackStart(introCard, false, false, 0)

        // единственная кнопка вкладки — «Добавить» (пункт 3 remote.txt)
        toolbar := boxNew(gtk.ORIENTATION_HORIZONTAL, 6)
        btnAdd := buttonNew("Добавить")
        ab, _ := btnAdd.GetStyleContext()
        ab.AddClass("suggested")
        addClass(btnAdd, "tbtn")
        btnAdd.SetTooltipText("Добавить веб-панель: тип, название, группа, адрес, при необходимости — логин и пароль")
        btnAdd.Connect("clicked", func() { u.editDialog(nil) })
        toolbar.PackStart(btnAdd, false, false, 0)
        root.PackStart(toolbar, false, false, 0)

        // область плиток
        card, outer := cardBox("Панели")
        u.cardFrame = card
        u.sections = boxNew(gtk.ORIENTATION_VERTICAL, 4)
        sc, _ := gtk.ScrolledWindowNew(nil, nil)
        sc.SetPolicy(gtk.POLICY_NEVER, gtk.POLICY_AUTOMATIC)
        sc.SetMinContentHeight(160)
        sc.Add(u.sections)
        outer.PackStart(sc, true, true, 0)
        root.PackStart(card, true, true, 0)

        // пустое состояние (когда панелей ещё нет)
        var emptyBox *gtk.Box
        u.emptyCard, emptyBox = cardBox("")
        eb := boxNew(gtk.ORIENTATION_VERTICAL, 8)
        eb.SetHAlign(gtk.ALIGN_CENTER)
        eb.SetMarginTop(18)
        eb.SetMarginBottom(18)
        img, _ := gtk.ImageNew()
        setIcon(img, "globe", currentPalette().Dim, 44)
        registerIcon(img, "globe")
        l1 := labelNew("Веб-панелей пока нет")
        addClass(l1, "ratitle")
        l2 := labelNew("Нажмите «Добавить» — появившаяся плитка откроется в браузере одним кликом.\n" +
                "Подойдёт для Grafana, Zabbix, Cockpit, веб-консолей и любых внутренних ресурсов.")
        addClass(l2, "ramuted")
        l2.SetXAlign(0)
        eb.PackStart(img, false, false, 0)
        eb.PackStart(l1, false, false, 0)
        eb.PackStart(l2, false, false, 0)
        emptyBox.PackStart(eb, false, false, 0)
        root.PackStart(u.emptyCard, false, false, 0)

        u.widget = root
        u.refresh()
        return u
}

// refresh перестраивает плитки: панели группируются по полю «Группа»
// (алфавитный порядок, пустая группа — «Без группы» в конце).
func (u *PanelsUI) refresh() {
        if u == nil || u.sections == nil {
                return
        }
        glibIdle(func() {
                // очистка секций
                u.sections.GetChildren().Foreach(func(item interface{}) {
                        if w, ok := item.(*gtk.Widget); ok {
                                u.sections.Remove(w)
                        }
                })
                panels := store.State.WebPanels
                u.emptyCard.SetVisible(len(panels) == 0)
                u.cardFrame.SetVisible(len(panels) > 0)

                // группировка
                groups := map[string][]WebPanel{}
                for _, p := range panels {
                        g := strings.TrimSpace(p.Group)
                        groups[g] = append(groups[g], p)
                }
                names := make([]string, 0, len(groups))
                for g := range groups {
                        names = append(names, g)
                }
                sort.Slice(names, func(i, j int) bool {
                        if (names[i] == "") != (names[j] == "") {
                                return names[j] == "" // пустые в конец
                        }
                        return names[i] < names[j]
                })

                for _, g := range names {
                        // v1.24.0: заголовок у КАЖДОЙ группы — и для «Без группы»
                        // тоже, иначе её плитки визуально сливаются с соседней секцией
                        title := strings.ToUpper(g)
                        if g == "" {
                                title = "БЕЗ ГРУППЫ"
                        }
                        lbl := labelNew(title)
                        addClass(lbl, "actsec")
                        lbl.SetXAlign(0)
                        u.sections.PackStart(lbl, false, false, 0)
                        fb, err := gtk.FlowBoxNew()
                        if err != nil {
                                continue
                        }
                        fb.SetSelectionMode(gtk.SELECTION_NONE)
                        fb.SetColumnSpacing(10)
                        fb.SetRowSpacing(10)
                        // v1.26.0 (доработка Б2.2): адаптивная сетка —
                        // FlowBox сам подбирает 3–6 плиток в ряд по ширине
                        fb.SetMinChildrenPerLine(3)
                        fb.SetMaxChildrenPerLine(6)
                        fb.SetHExpand(true)
                        list := groups[g]
                        sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
                        for _, p := range list {
                                p := p
                                fb.Add(u.makeTile(p))
                        }
                        u.sections.PackStart(fb, false, false, 0)
                }
                u.sections.ShowAll()
        })
}

// makeTile — одна плитка: иконка, название, адрес, тип; клик — открыть,
// карандаш в углу — изменить, правый клик — меню.
func (u *PanelsUI) makeTile(p WebPanel) gtk.IWidget {
        tile, _ := gtk.ButtonNew()
        addClass(tile, "paneltile")
        tile.SetTooltipText(p.URL + "\n\nКлик — открыть в браузере · правый клик — меню")

        vb := boxNew(gtk.ORIENTATION_VERTICAL, 5)
        vb.SetSizeRequest(176, -1)

        // иконка: кэшированный favicon или программный глобус
        img, _ := gtk.ImageNew()
        if px := loadPanelPixbuf(p); px != nil {
                img.SetFromPixbuf(px)
        } else {
                setIcon(img, "globe", currentPalette().Accent, 44)
                registerIcon(img, "globe")
        }
        img.SetVAlign(gtk.ALIGN_CENTER)
        vb.PackStart(img, false, false, 0)

        nameLbl := labelNew(p.Name)
        nl, _ := nameLbl.GetStyleContext()
        nl.AddClass("panelname")
        nameLbl.SetXAlign(0)
        nameLbl.SetEllipsize(pango.ELLIPSIZE_END)
        vb.PackStart(nameLbl, false, false, 0)

        urlLbl := labelNew(panelOrigin(p.URL))
        ul, _ := urlLbl.GetStyleContext()
        ul.AddClass("ramuted")
        urlLbl.SetXAlign(0)
        urlLbl.SetEllipsize(pango.ELLIPSIZE_END)

        // v1.26.0 (доработка Б2.2): точка доступности панели — фоновый
        // TCP-пинг порта (зелёная — онлайн, красная — сервис недоступен)
        statLbl := labelNew("")
        statLbl.SetXAlign(0)
        vb.PackStart(urlLbl, false, false, 0)
        vb.PackStart(statLbl, false, false, 0)
        panelStatusProbe(p.URL, statLbl)

        meta := p.Type
        if meta == "" {
                meta = "Веб-интерфейс"
        }
        metaLbl := labelNew(meta)
        ml, _ := metaLbl.GetStyleContext()
        ml.AddClass("ramuted")
        metaLbl.SetXAlign(0)
        vb.PackStart(metaLbl, false, false, 0)

        tile.Add(vb)

        tile.Connect("clicked", func() { u.openPanel(p) })
        tile.Connect("button-press-event", func(_ *gtk.Button, ev *gdk.Event) bool {
                ke := gdk.EventButtonNewFromEvent(ev)
                if ke.Button() == 3 {
                        u.tileMenu(p)
                        return true
                }
                return false
        })

        // контейнер: плитка + кнопки в правом верхнем углу. v1.27.0
        // (пункт 3 remote.txt): у панелей с авторизацией появились кнопки
        // «скопировать логин» и «скопировать пароль» — userinfo-подстановка
        // работает не для всех браузеров/форм входа, а скопированные
        // креды можно вставить в любую форму входа вручную.
        ov, _ := gtk.OverlayNew()
        ov.Add(tile)

        corner := boxNew(gtk.ORIENTATION_VERTICAL, 4)
        if p.Auth {
                if user := strings.TrimSpace(p.User); user != "" {
                        bUser, _ := NewIconButton("user", "Копировать логин: "+user)
                        addClass(bUser, "paneltile-edit")
                        bUser.Connect("clicked", func() {
                                copyPanelText(user, "Логин панели «"+p.Name+"» скопирован")
                        })
                        corner.PackStart(bUser, false, false, 0)
                }
                if pass := store.PanelPass(p.ID); pass != "" {
                        bPass, _ := NewIconButton("shield", "Копировать пароль панели в буфер обмена")
                        addClass(bPass, "paneltile-edit")
                        bPass.Connect("clicked", func() {
                                copyPanelText(pass, "Пароль панели «"+p.Name+"» скопирован в буфер обмена")
                        })
                        corner.PackStart(bPass, false, false, 0)
                }
        }
        edit, _ := gtk.ButtonNew()
        eimg, _ := gtk.ImageNew()
        setIcon(eimg, "pencil", currentPalette().Dim, 13)
        registerIcon(eimg, "pencil")
        edit.Add(eimg)
        addClass(edit, "paneltile-edit")
        edit.SetTooltipText("Изменить «" + p.Name + "»")
        edit.Connect("clicked", func() { u.editDialog(&p) })
        corner.PackStart(edit, false, false, 0)
        corner.SetHAlign(gtk.ALIGN_END)
        corner.SetVAlign(gtk.ALIGN_START)
        corner.SetMarginTop(6)
        corner.SetMarginEnd(6)
        ov.AddOverlay(corner)
        return ov
}

// tileMenu — контекстное меню плитки: Открыть / Изменить / Дублировать / Удалить.
func (u *PanelsUI) tileMenu(p WebPanel) {
        menu, err := gtk.MenuNew()
        if err != nil {
                return
        }
        mi := func(title string, fn func()) {
                it, err := gtk.MenuItemNewWithLabel(title)
                if err != nil {
                        return
                }
                it.Connect("activate", fn)
                menu.Append(it)
        }
        mi("Открыть в браузере", func() { u.openPanel(p) })
        // v1.27.0 (пункт 3 remote.txt): копирование кредов из меню плитки
        if p.Auth {
                if user := strings.TrimSpace(p.User); user != "" {
                        mi("Копировать логин", func() {
                                copyPanelText(user, "Логин панели «"+p.Name+"» скопирован")
                        })
                }
                if pass := store.PanelPass(p.ID); pass != "" {
                        mi("Копировать пароль", func() {
                                copyPanelText(pass, "Пароль панели «"+p.Name+"» скопирован в буфер обмена")
                        })
                }
        }
        mi("Изменить…", func() { u.editDialog(&p) })
        mi("Дублировать", func() {
                np := p
                np.ID = newPanelID()
                np.Name = p.Name + " (копия)"
                np.Icon = ""
                store.State.WebPanels = append(store.State.WebPanels, np)
                if v := store.PanelPass(p.ID); v != "" {
                        store.SetPanelPass(np.ID, v)
                }
                _ = saveWebPanels()
                u.refresh()
        })
        mi("Удалить", func() { u.deletePanel(p) })
        menu.ShowAll()
        menu.PopupAtPointer(nil)
}

// deletePanel — удалить плитку с подтверждением (иконка и пароль тоже).
func (u *PanelsUI) deletePanel(p WebPanel) {
        if !confirmDialog(app.window, "Удалить веб-панель «"+p.Name+"»?\nХранённый пароль панели тоже будет удалён.") {
                return
        }
        list := make([]WebPanel, 0, len(store.State.WebPanels))
        for _, q := range store.State.WebPanels {
                if q.ID != p.ID {
                        list = append(list, q)
                }
        }
        store.State.WebPanels = list
        store.SetPanelPass(p.ID, "")
        if p.Icon != "" {
                _ = os.Remove(p.Icon)
        }
        _ = saveWebPanels()
        logf("info", "🌐 Веб-панель удалена: %s", p.Name)
        u.refresh()
}

// copyPanelIcon — копировать выбранную пользователем картинку в каталог
// иконок (v1.25.0): возвращает путь к копии, которую безопасно хранить в
// state.json (исходный файл может лежать во /tmp или быть перемещён).
func copyPanelIcon(id, src string) (string, error) {
        ext := strings.ToLower(filepath.Ext(src))
        switch ext {
        case ".png", ".jpg", ".jpeg", ".gif", ".svg", ".webp", ".ico", ".bmp":
        default:
                return "", fmt.Errorf("неподдерживаемый формат %q — используйте PNG/JPG/GIF/SVG/ICO", ext)
        }
        data, err := os.ReadFile(src)
        if err != nil {
                return "", err
        }
        dst := filepath.Join(panelIconsDir(), "icon-"+id+ext)
        if err := os.WriteFile(dst, data, 0600); err != nil {
                return "", err
        }
        return dst, nil
}

// copyPanelText — скопировать строку в буфер обмена (v1.27.0, пункт 3
// remote.txt: у плиток веб-панелей не было кнопок «скопировать логин и
// пароль»). okMsg — сообщение в журнал и строку состояния; пароль сам
// в журнал и статус НЕ пишется, только факт копирования.
func copyPanelText(s, okMsg string) bool {
        cb, err := gtk.ClipboardGet(gdk.SELECTION_CLIPBOARD)
        if err != nil || cb == nil {
                return false
        }
        cb.SetText(s)
        logf("ok", "📋 %s", okMsg)
        if app != nil {
                app.setStatus(okMsg)
        }
        return true
}

// openPanel — открыть адрес ресурса в браузере по умолчанию; при
// включённой авторизации подставляет логин/пароль в адрес (userinfo).
func (u *PanelsUI) openPanel(p WebPanel) {
        urlStr := normalizePanelURL(p.URL)
        if urlStr == "" {
                warnDialog(app.window, "У панели «"+p.Name+"» пустой адрес — нажмите на плитке правый клик → «Изменить»")
                return
        }
        // v1.25.0 (запрос пользователя): при открытии подставлять логин и
        // пароль — адрес с userinfo (https://user:пароль@host): браузер
        // отправит Basic-аутентификацию автоматически, форму вводить не
        // придётся. Пароль в журнал НЕ пишется — только логин.
        openURL := urlStr
        note := ""
        if p.Auth {
                user := strings.TrimSpace(p.User)
                pass := store.PanelPass(p.ID)
                if user != "" || pass != "" {
                        if uu, err := url.Parse(urlStr); err == nil && (uu.Scheme == "http" || uu.Scheme == "https") {
                                uu.User = url.UserPassword(user, pass)
                                openURL = uu.String()
                                note = " (с авторизацией: " + user + ")"
                        }
                }
        }
        logf("info", "🌐 Открывается веб-панель «%s»: %s%s", p.Name, urlStr, note)
        if err := exec.Command("xdg-open", openURL).Start(); err != nil {
                infoDialog(app.window, "Откройте в браузере: "+urlStr)
        }
}

// ---------- диалог добавления/изменения ----------

// editDialog — диалог панели: Тип (список), Название, Группа, URL,
// Авторизация (чекбокс), Логин, Пароль. Кнопки: «Сохранить»,
// «Сохранить и проверить» и «Отмена» (пункт 3 remote.txt).
func (u *PanelsUI) editDialog(p *WebPanel) {
        isNew := p == nil
        work := WebPanel{}
        if isNew {
                work.ID = newPanelID()
                work.Type = panelTypes[0]
        } else {
                work = *p
        }

        title := "Добавить веб-панель"
        if !isNew {
                title = "Изменить веб-панель"
        }
        d, err := gtk.DialogNewWithButtons(
                title, app.window, gtk.DIALOG_MODAL,
                []interface{}{"Сохранить и проверить", gtk.ResponseType(100)},
                []interface{}{"Сохранить", gtk.RESPONSE_ACCEPT},
                []interface{}{"Отмена", gtk.RESPONSE_CANCEL},
        )
        if err != nil {
                return
        }
        defer d.Destroy()
        defer unregisterModal()
        registerModal(d)
        d.SetDefaultSize(560, -1)

        ca, _ := d.GetContentArea()
        grid := mkGrid()
        grid.w.SetRowSpacing(8)
        grid.w.SetColumnSpacing(10)
        row := 0

        // Тип — выпадающий список
        typeC, _ := gtk.ComboBoxTextNew()
        for _, t := range panelTypes {
                typeC.AppendText(t)
        }
        if idx := indexOfType(panelTypes, work.Type); idx >= 0 {
                typeC.SetActive(idx)
        } else {
                typeC.SetActive(0)
        }
        grid.attach(labelNew("Тип:"), 0, row, 1, 1)
        grid.attach(typeC, 1, row, 1, 1)
        row++

        nameE := entryNew("Например: Grafana — метрики хостов")
        nameE.SetText(work.Name)
        grid.attach(labelNew("Название:"), 0, row, 1, 1)
        grid.attach(nameE, 1, row, 1, 1)
        row++

        groupE := entryNew("Например: Продакшен (пусто — «Без группы»)")
        groupE.SetText(work.Group)
        grid.attach(labelNew("Группа:"), 0, row, 1, 1)
        grid.attach(groupE, 1, row, 1, 1)
        row++

        urlE := entryNew("https://grafana.example.local/")
        urlE.SetText(work.URL)
        grid.attach(labelNew("URL:"), 0, row, 1, 1)
        grid.attach(urlE, 1, row, 1, 1)
        row++

        // v1.25.0 (запрос пользователя): при создании/правке можно добавить
        // СВОЮ картинку-иконку — файл копируется в каталог иконок, и плитка
        // показывает его вместо favicon. «Сбросить» возвращает автозагрузку.
        iconE := entryNew("Путь к картинке (PNG/JPG/SVG/GIF/ICO) — пусто: favicon автоматически")
        iconE.SetText(work.Icon)
        iconBtn, _ := gtk.ButtonNewWithLabel("Обзор…")
        iconBtn.Connect("clicked", func() {
                f := fileChooserFiltered(app.window, "Выбор картинки-иконки панели", gtk.FILE_CHOOSER_ACTION_OPEN, "", []string{"*.png", "*.jpg", "*.jpeg", "*.gif", "*.svg", "*.ico"})
                if f != "" {
                        iconE.SetText(f)
                }
        })
        iconClr, _ := gtk.ButtonNewWithLabel("Сбросить")
        iconClr.Connect("clicked", func() { iconE.SetText("") })
        iconRow := boxNew(gtk.ORIENTATION_HORIZONTAL, 4)
        iconRow.PackStart(iconE, true, true, 0)
        iconRow.PackStart(iconBtn, false, false, 0)
        iconRow.PackStart(iconClr, false, false, 0)
        grid.attach(labelNew("Иконка:"), 0, row, 1, 1)
        grid.attach(iconRow, 1, row, 1, 1)
        row++

        authC, _ := gtk.CheckButtonNewWithLabel("Требуется авторизация (хранить логин и пароль)")
        authC.SetActive(work.Auth)
        grid.attach(authC, 1, row, 1, 1)
        row++

        userE := entryNew("Логин для веб-панели")
        userE.SetText(work.User)
        grid.attach(labelNew("Логин:"), 0, row, 1, 1)
        grid.attach(userE, 1, row, 1, 1)
        row++

        passE := entryNew("Пароль веб-панели (не показывается)")
        passE.SetVisibility(false)
        passE.SetText(store.PanelPass(work.ID))
        passRow := boxNew(gtk.ORIENTATION_HORIZONTAL, 4)
        passRow.PackStart(passE, true, true, 0)
        passRow.PackStart(mkEyeButton(passE), false, false, 0)
        grid.attach(labelNew("Пароль:"), 0, row, 1, 1)
        grid.attach(passRow, 1, row, 1, 1)
        row++

        hint := labelNew("Пароль хранится только на этом компьютере — зашифрованный AES-256-GCM в state.json.\n" +
                "Логин и пароль копируются кнопками в углу плитки или в её правом клике;\n" +
                "для Basic-авторизации они подставляются в адрес автоматически.\n" +
                "«Сохранить и проверить» откроет адрес и покажет код ответа сервера.")
        addClass(hint, "ramuted")
        hint.SetXAlign(0)
        hint.SetLineWrap(true)
        grid.attach(hint, 0, row, 2, 1)

        setAuthSensitive := func() {
                on := authC.GetActive()
                userE.SetSensitive(on)
                passE.SetSensitive(on)
        }
        authC.Connect("toggled", setAuthSensitive)
        setAuthSensitive()

        ca.PackStart(grid.w, true, true, 8)
        d.ShowAll() // без этого содержимое диалога скрыто — виден только ряд кнопок

        // saveFields — собрать значения из полей в work (с валидацией).
        saveFields := func() bool {
                name := strings.TrimSpace(entText(nameE))
                rawURL := normalizePanelURL(entText(urlE))
                if name == "" {
                        warnDialog(app.window, "Укажите название панели")
                        return false
                }
                if rawURL == "" {
                        warnDialog(app.window, "Укажите адрес панели (URL)\nНапример: https://grafana.example.local/")
                        return false
                }
                work.Name = name
                work.URL = rawURL
                work.Type = panelTypes[indexOfType(panelTypes, typeC.GetActiveText())]
                if work.Type == "" {
                        work.Type = panelTypes[0]
                }
                work.Group = strings.TrimSpace(entText(groupE))
                work.Auth = authC.GetActive()
                work.User = strings.TrimSpace(entText(userE))
                // v1.25.0: своя картинка-иконка — копия в каталог иконок.
                iconSrc := strings.TrimSpace(entText(iconE))
                switch {
                case iconSrc == "":
                        work.Icon = "" // сброс: вернётся автозагрузка favicon
                case iconSrc == work.Icon:
                        // путь не менялся — не трогаем
                default:
                        cp, err := copyPanelIcon(work.ID, iconSrc)
                        if err != nil {
                                warnDialog(app.window, "Иконка: "+err.Error())
                                return false
                        }
                        work.Icon = cp
                }
                return true
        }

        // persist — записать work в state.json (+ пароль), обновить плитки,
        // запустить фоновую загрузку иконки.
        persist := func() {
                // найти и заменить существующую запись по ID
                found := false
                for i := range store.State.WebPanels {
                        if store.State.WebPanels[i].ID == work.ID {
                                // v1.25.0: Icon теперь полностью управляется диалогом
                                // (свой файл или сброс) — прежнее «сохранение старого
                                // пути» мешало сбросу иконки.
                                store.State.WebPanels[i] = work
                                found = true
                                break
                        }
                }
                if !found {
                        store.State.WebPanels = append(store.State.WebPanels, work)
                }
                if work.Auth {
                        store.SetPanelPass(work.ID, entText(passE))
                } else {
                        store.SetPanelPass(work.ID, "")
                }
                _ = saveWebPanels()
                if work.Auth {
                        logf("ok", "🌐 Веб-панель «%s» сохранена (пароль зашифрован AES-GCM)", work.Name)
                } else {
                        logf("ok", "🌐 Веб-панель «%s» сохранена", work.Name)
                }
                u.refresh()
                go fetchPanelIcon(&work, func() { u.refresh() })
        }

        checkAndReport := func() {
                urlStr := work.URL
                logf("info", "🔎 Проверка веб-панели «%s»: %s", work.Name, urlStr)
                code, dur, err := httpProbe(urlStr, work.Auth, work.User, store.PanelPass(work.ID))
                if err != nil {
                        logf("warn", "🔎 Веб-панель «%s»: %v", work.Name, err)
                        warnDialog(app.window, "Панель «"+work.Name+"» не отвечает:\n\n"+err.Error()+
                                "\n\nАдрес сохранён — проверьте доступность ресурса (VPN/внутренняя сеть).")
                        return
                }
                logf("ok", "🔎 Веб-панель «%s»: HTTP %d (%s)", work.Name, code, dur)
                infoDialog(app.window, fmt.Sprintf("Панель «%s» отвечает.\n\nHTTP %d · %s", work.Name, code, dur))
        }

        for {
                resp := d.Run()
                switch resp {
                case gtk.RESPONSE_ACCEPT:
                        if saveFields() {
                                persist()
                                d.Destroy()
                                return
                        }
                case gtk.ResponseType(100): // «Сохранить и проверить»
                        if saveFields() {
                                persist()
                                checkAndReport()
                                d.Destroy()
                                return
                        }
                default: // Отмена, закрытие окна
                        d.Destroy()
                        return
                }
        }
}

// ---------- иконка ресурса ----------

// loadPanelPixbuf — кэшированная иконка панели (или nil → глобус-фолбэк).
func loadPanelPixbuf(p WebPanel) *gdk.Pixbuf {
        if p.Icon == "" {
                return nil
        }
        if _, err := os.Stat(p.Icon); err != nil {
                return nil
        }
        px, err := gdk.PixbufNewFromFileAtSize(p.Icon, 48, 48)
        if err != nil {
                return nil
        }
        return px
}

// fetchPanelIcon — фоновая загрузка favicon ресурса: страница origin →
// <link rel="icon">, затем /favicon.ico и /apple-touch-icon.png. Найденный
// файл кэшируется в configDir/panel_icons/<id>.<ext> и подставляется в плитку.
func fetchPanelIcon(p *WebPanel, done func()) {
        if p == nil || strings.TrimSpace(p.URL) == "" {
                return
        }
        // v1.25.0: иконка уже есть (свой файл пользователя или кэшированный
        // favicon) — не перезаписываем её фоновым скачиванием.
        if p.Icon != "" {
                return
        }
        origin := panelOrigin(normalizePanelURL(p.URL))
        if origin == "" {
                return
        }
        client := &http.Client{
                Timeout: 7 * time.Second,
                Transport: &http.Transport{
                        TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, // внутренние панели с самоподписанными сертификатами
                },
        }
        get := func(u string) ([]byte, string, error) {
                resp, err := client.Get(u)
                if err != nil {
                        return nil, "", err
                }
                defer resp.Body.Close()
                if resp.StatusCode != http.StatusOK {
                        return nil, "", fmt.Errorf("HTTP %d", resp.StatusCode)
                }
                data, err := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
                if err != nil {
                        return nil, "", err
                }
                return data, resp.Header.Get("Content-Type"), nil
        }

        // 1) страница origin — вытащить <link rel="… icon …" href="…">
        var candidates []string
        if data, ctype, err := get(origin + "/"); err == nil && strings.Contains(ctype, "text/html") {
                candidates = extractIconLinks(string(data))
        }
        candidates = append(candidates, origin+"/favicon.ico", origin+"/apple-touch-icon.png")

        // 2) перебор кандидатов до первого изображения
        for _, cu := range candidates {
                full := cu
                if !strings.HasPrefix(full, "http") {
                        full = origin + full
                }
                data, ctype, err := get(full)
                if err != nil || !sniffImage(data, ctype) {
                        continue
                }
                ext := imageExt(data, ctype)
                if ext == "" { // SVG и прочее — pixbuf может не загрузить
                        continue
                }
                path := filepath.Join(panelIconsDir(), p.ID+"."+ext)
                if err := os.WriteFile(path, data, 0600); err != nil {
                        continue
                }
                // записать путь в state и перерисовать плитки
                for i := range store.State.WebPanels {
                        if store.State.WebPanels[i].ID == p.ID {
                                store.State.WebPanels[i].Icon = path
                                break
                        }
                }
                _ = saveWebPanels()
                logf("info", "🖼 Иконка веб-панели «%s» загружена", p.Name)
                if done != nil {
                        done()
                }
                return
        }
}

// extractIconLinks — первые до 4 href из <link rel="…icon…">.
var reIconLink = regexp.MustCompile(`(?i)<link[^>]+rel="[^"]*icon[^"]*"[^>]*>`)

var reIconHref = regexp.MustCompile(`(?i)href="([^"]+)"`)

func extractIconLinks(html string) []string {
        var out []string
        for _, tag := range reIconLink.FindAllString(html, 4) {
                if m := reIconHref.FindStringSubmatch(tag); m != nil {
                        out = append(out, unescapeHTMLAttr(m[1]))
                }
        }
        return out
}

// unescapeHTMLAttr — базовые HTML-сущности в атрибутах href favicon-ссылки.
func unescapeHTMLAttr(s string) string {
        return strings.NewReplacer(
                "&amp;", "&", "&lt;", "<", "&gt;", ">", "&quot;", "\"", "&#39;", "'",
        ).Replace(s)
}

// sniffImage — выглядит ли тело ответа как растровое изображение
// (PNG/JPEG/GIF/ICO/BMP/WebP) — SVG не считаем (pixbuf без rsvg может не открыть).
func sniffImage(data []byte, ctype string) bool {
        if len(data) < 8 {
                return false
        }
        if len(ctype) > 0 && strings.Contains(ctype, "image/") && !strings.Contains(ctype, "svg") {
                return true
        }
        m := string(data[:8])
        switch {
        case strings.HasPrefix(m, "\x89PNG"):
                return true
        case strings.HasPrefix(m, "\xff\xd8"):
                return true
        case strings.HasPrefix(m, "GIF8"):
                return true
        case strings.HasPrefix(m, "BM"):
                return true
        case data[0] == 0x00 && data[1] == 0x00 && data[2] == 0x01 && data[3] == 0x00: // ICO
                return true
        case m == "RIFF" && string(data[8:12]) == "WEBP":
                return true
        }
        return false
}

// imageExt — расширение по магическим байтам ("" — не сохраняем).
func imageExt(data []byte, ctype string) string {
        switch {
        case strings.HasPrefix(string(data), "\x89PNG"):
                return "png"
        case strings.HasPrefix(string(data), "\xff\xd8"):
                return "jpg"
        case strings.HasPrefix(string(data), "GIF8"):
                return "gif"
        case data[0] == 0x00 && data[1] == 0x00 && data[2] == 0x01 && data[3] == 0x00:
                return "ico"
        case strings.Contains(ctype, "webp"):
                return "webp"
        case strings.Contains(ctype, "x-ms-bmp") || strings.HasPrefix(string(data), "BM"):
                return "bmp"
        }
        return ""
}

// ---------- проверка адреса ----------

// httpProbe — GET адреса с таймаутом 7 с; при auth=true — Basic-авторизация.
// Возвращает код ответа и время выполнения.
func httpProbe(u string, auth bool, user, pass string) (int, time.Duration, error) {
        start := time.Now()
        client := &http.Client{
                Timeout: 7 * time.Second,
                Transport: &http.Transport{
                        TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, // проверка доступности, не безопасности
                },
        }
        req, err := http.NewRequest(http.MethodGet, u, nil)
        if err != nil {
                return 0, 0, err
        }
        if auth && user != "" {
                req.SetBasicAuth(user, pass)
        }
        resp, err := client.Do(req)
        if err != nil {
                return 0, 0, err
        }
        defer resp.Body.Close()
        io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
        return resp.StatusCode, time.Since(start).Round(time.Millisecond), nil
}

// panelStatusProbe — фоновая проверка TCP-порта веб-панели и обновление
// точки-статуса на плитке (Блок 2 п.2 доработки). GUI не блокируется.
func panelStatusProbe(rawURL string, lbl *gtk.Label) {
        go func() {
                addr := hostPortOfURL(rawURL)
                ok := false
                if addr != "" {
                        c, err := net.DialTimeout("tcp", addr, 3*time.Second)
                        if err == nil {
                                ok = true
                                _ = c.Close()
                        }
                }
                glibIdle(func() {
                        if lbl == nil {
                                return
                        }
                        p := currentPalette()
                        if ok {
                                lbl.SetMarkup(fmt.Sprintf(
                                        "<span foreground=\"%s\">●</span> <span foreground=\"%s\">онлайн</span>",
                                        p.Ok, p.Dim))
                        } else {
                                lbl.SetMarkup(fmt.Sprintf(
                                        "<span foreground=\"%s\">●</span> <span foreground=\"%s\">недоступен</span>",
                                        p.Danger, p.Dim))
                        }
                })
        }()
}

// hostPortOfURL — «хост:порт» из URL панели (порт по умолчанию из схемы).
func hostPortOfURL(raw string) string {
        u, err := url.Parse(strings.TrimSpace(raw))
        if err != nil || u.Host == "" {
                return ""
        }
        if u.Port() != "" {
                return u.Host
        }
        switch strings.ToLower(u.Scheme) {
        case "https":
                return u.Host + ":443"
        case "http":
                return u.Host + ":80"
        }
        return u.Host + ":8080"
}
