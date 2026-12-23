package main

// palette.go — глобальная палитра команд Ctrl+K (v1.25.0, Этап 2 ТЗ
// «Новый дизайн», компонент «Enterprise Desktop 2.0»).
//
// Открытие: Ctrl+K в главном окне (ui.go) либо клик по поисковой строке
// топбара (app.searchBtn). Палитра — карточка-оверлей ВНУТРИ главного
// окна (GtkOverlay поверх контента) с GtkSearchEntry и списком результатов
// GtkListBox:
//   • Разделы  — все navItems (app.activateNav);
//   • Хосты    — store.State.Hosts («Хосты» + selectHostsByIP, лимит 40);
//   • Шаблоны  — store.State.Templates («Библиотека» + selectByName, лимит 20);
//   • Действия — Настройки, О программе, Свернуть меню, Обновить метрики,
//                перезагрузка/выключение выделенных.
// Поиск — подстрока без учёта регистра по заголовку, подзаголовку и типу
// строки; пустой запрос показывает разделы и действия. Клавиатура: ↑/↓ —
// выбор с закольцовыванием, Enter — активировать выбранное (по умолчанию
// первое), Esc — закрыть, Ctrl+Enter на хосте — сразу терминал.
//
// v1.27.0 (пункт 4 remote.txt — «Ctrl K не работает»): раньше палитра была
// ОТДЕЛЬНЫМ toplevel-окном (GtkWindow, затем gtk.Dialog). Под X11 без
// композитора (РЕД ОС, Mate; Xvfb) отдельное окно поверх главного окна с
// RGBA-визуалом не перерисовывается: вместо содержимого — чёрный
// прямоугольник. Проверено минимальными репро (palmin) и в приложении:
// любые отдельные окна поверх RGBA-родителя не получают кадры. Лечение:
// палитра стала оверлеем внутри главного окна — рисуется вместе с ним
// всегда, на любой системе (тот же приём, что у «Требуют внимания» и
// hover-действий).

import (
        "strings"

        "github.com/gotk3/gotk3/gdk"
        "github.com/gotk3/gotk3/gtk"
)

// paletteCmd — одна команда палитры (строка результата поиска).
type paletteCmd struct {
        kind  string // тип строки: «Раздел», «Хост», «Шаблон», «Действие»
        icon  string // вид значка (setIcon): server, copy, gear, info, menu, pulse…
        title string // заголовок строки
        sub   string // подзаголовок (IP/группа, описание, подсказка)
        navID string // «Раздел»/«Хост»/«Шаблон» — идентификатор страницы (navItems.id)
        ip    string // «Хост» — IP для app.hostsUI.selectHostsByIP
        tpl   string // «Шаблон» — имя шаблона для app.tplUI.selectByName
        run   func() // «Действие» — сама команда
}

// Хэндлы построенной палитры (создаётся один раз в buildPaletteOverlay).
var (
        palBox      *gtk.Box            // сама карточка палитры (скрыта)
        palDim      *gtk.EventBox       // затемнение + ловушка кликов вокруг
        palEntry    *gtk.SearchEntry    // строка поиска
        palLB       *gtk.ListBox        // список результатов
        palScroll   *gtk.ScrolledWindow // прокрутка списка
        palRows     []*gtk.ListBoxRow   // видимые строки (в порядке списка)
        palCur      []paletteCmd        // команды, соответствующие строкам
        palSel      int                 // индекс выбранной строки
        palVisible  bool                // открыта ли палитра
        palRebuild  func()              // пересборка списка по запросу
        palSetSel   func(idx int)       // выбрать строку idx
        palActivate func(idx int)       // выполнить выбранную команду
)

// Ограничения индекса (ТЗ Этап 2): не показывать сотни строк в одном списке.
const (
        paletteHostsLimit = 40
        paletteTplLimit   = 20
)

// keyIs — совпадение клавиши независимо от раскладки (v1.27.0): в русской
// ЙЦУКЕН-раскладке латинская буква даёт кириллический keyval, и Ctrl+K
// приходил как «л» — глобальный поиск «не работал». Соответствия:
// K → л (Cyrillic_el), F → а (Cyrillic_a), A → ф (Cyrillic_ef),
// S → ы (Cyrillic_yeru). cyr == 0 — проверять только латинскую.
func keyIs(ke *gdk.EventKey, latin, cyr uint) bool {
        kv := ke.KeyVal()
        return kv == latin || (cyr != 0 && kv == cyr)
}

// buildPaletteIndex собирает полный индекс команд палитры. Вызывается при
// каждом открытии окна, чтобы в списке были актуальные хосты и шаблоны.
func buildPaletteIndex() []paletteCmd {
        cmds := make([]paletteCmd, 0, len(navItems)+paletteHostsLimit+paletteTplLimit+4)

        // разделы — все страницы приложения (плоский список navItems)
        for _, it := range navItems {
                cmds = append(cmds, paletteCmd{
                        kind: "Раздел", icon: it.icon, title: it.label,
                        sub: "Перейти в раздел", navID: it.id,
                })
        }

        if store != nil {
                // хосты — заголовок DisplayName(), подзаголовок IP (+ группа)
                n := 0
                for _, h := range store.State.Hosts {
                        if n >= paletteHostsLimit {
                                break
                        }
                        sub := h.IP
                        if h.Group != "" {
                                sub = h.IP + " · " + h.Group
                        }
                        cmds = append(cmds, paletteCmd{
                                kind: "Хост", icon: "server", title: h.DisplayName(),
                                sub: sub, navID: "hosts", ip: h.IP,
                        })
                        n++
                }

                // шаблоны — по имени, подзаголовок — описание из Template.Description
                m := 0
                for _, t := range store.State.Templates {
                        if m >= paletteTplLimit {
                                break
                        }
                        sub := t.Description
                        if strings.TrimSpace(sub) == "" {
                                sub = "Шаблон плейбука"
                        }
                        cmds = append(cmds, paletteCmd{
                                kind: "Шаблон", icon: "copy", title: t.Name,
                                sub: sub, navID: "templates", tpl: t.Name,
                        })
                        m++
                }
        }

        // действия — быстрые команды без перехода на страницу
        cmds = append(cmds,
                paletteCmd{kind: "Действие", icon: "gear", title: "Настройки",
                        sub: "Открыть настройки приложения",
                        run: func() { showSettingsDialog() }},
                paletteCmd{kind: "Действие", icon: "info", title: "О программе",
                        sub: "Версия и информация о сборке",
                        run: func() { showAboutDialog() }},
                paletteCmd{kind: "Действие", icon: "menu", title: "Свернуть меню",
                        sub: "Показать/скрыть боковую панель",
                        run: func() {
                                if app != nil {
                                        app.toggleSidebar()
                                }
                        }},
                paletteCmd{kind: "Действие", icon: "pulse", title: "Обновить метрики",
                        sub: "Опросить все хосты мониторинга",
                        run: func() {
                                if app != nil && app.monUI != nil {
                                        go app.monUI.refreshOnce()
                                }
                        }},
                // v1.26.0 (доработка Б2.3): «написать reboot и нажать Enter» —
                // быстрые действия над отмеченными хостами прямо из палитры
                paletteCmd{kind: "Действие", icon: "restart", title: "Перезагрузить выделенные",
                        sub: "reboot для отмеченных хостов (с подтверждением)",
                        run: func() {
                                if app != nil && app.hostsUI != nil {
                                        app.hostsUI.powerAction("reboot")
                                }
                        }},
                paletteCmd{kind: "Действие", icon: "power", title: "Выключить выделенные",
                        sub: "shutdown -h для отмеченных хостов (с подтверждением)",
                        run: func() {
                                if app != nil && app.hostsUI != nil {
                                        app.hostsUI.powerAction("poweroff")
                                }
                        }},
        )
        return cmds
}

// paletteFilter — нечёткий поиск: каждое слово запроса должно встретиться
// подстрокой (без учёта регистра) в заголовке, подзаголовке или типе строки.
// Пустой запрос показывает только разделы и действия (все).
func paletteFilter(c paletteCmd, q string) bool {
        if strings.TrimSpace(q) == "" {
                return c.kind == "Раздел" || c.kind == "Действие"
        }
        hay := strings.ToLower(c.title + " " + c.sub + " " + c.kind)
        for _, tok := range strings.Fields(strings.ToLower(q)) {
                if !strings.Contains(hay, tok) {
                        return false
                }
        }
        return true
}

// makePaletteRow — строка результата: [значок] Заголовок / подзаголовок.
// Подзаголовок помечен классом .palkind и, кроме того, Pango-разметкой
// (цвет Dim, мелкий размер): правило .palrow label в теме перебивает
// .palkind по специфичности CSS (класс+элемент против класса), поэтому
// размер/цвет подзаголовка продублированы разметкой.
func makePaletteRow(c paletteCmd) *gtk.ListBoxRow {
        row, err := gtk.ListBoxRowNew()
        if err != nil || row == nil {
                return nil
        }
        addClass(row, "palrow")
        row.SetCanFocus(false) // фокус всегда остаётся в строке поиска

        h := boxNew(gtk.ORIENTATION_HORIZONTAL, 9)
        img, _ := gtk.ImageNew()
        setIcon(img, c.icon, currentPalette().Dim, 16)
        h.PackStart(img, false, false, 0)

        vb := boxNew(gtk.ORIENTATION_VERTICAL, 0)
        t := labelNew(c.title)
        t.SetHAlign(gtk.ALIGN_START)
        t.SetXAlign(0)
        vb.PackStart(t, false, false, 0)

        s := labelNew("")
        addClass(s, "palkind")
        s.SetMarkup(`<span size="8700" foreground="` + currentPalette().Dim + `">` +
                escapeMarkup(c.sub) + `</span>`)
        s.SetHAlign(gtk.ALIGN_START)
        s.SetXAlign(0)
        vb.PackStart(s, false, false, 0)

        h.PackStart(vb, true, true, 0)
        row.Add(h)
        return row
}

// buildPaletteOverlay — создаёт оверлей палитры команд и добавляет его
// поверх контента главного окна (вызывается один раз из buildMainWindow).
// До вызова openCommandPalette оверлей скрыт.
func buildPaletteOverlay(ov *gtk.Overlay) {
        if ov == nil {
                return
        }

        // затемнение фона: ловит клики «мимо палитры» — закрытие
        palDim, _ = gtk.EventBoxNew()
        addClass(palDim, "paldim")
        palDim.SetHAlign(gtk.ALIGN_FILL)
        palDim.SetVAlign(gtk.ALIGN_FILL)
        palDim.Connect("button-press-event", func(_ *gtk.EventBox, ev *gdk.Event) bool {
                paletteClose()
                return true
        })
        ov.AddOverlay(palDim)

        // карточка палитры по центру
        palBox = boxNew(gtk.ORIENTATION_VERTICAL, 0)
        addClass(palBox, "rapalette")
        palBox.SetHAlign(gtk.ALIGN_CENTER)
        palBox.SetVAlign(gtk.ALIGN_CENTER)
        palBox.SetSizeRequest(560, 470)

        // строка поиска сверху (стиль крупного поля задаёт .rapalette entry)
        entry, serr := gtk.SearchEntryNew()
        if serr != nil || entry == nil {
                return
        }
        palEntry = entry
        entry.SetPlaceholderText("Поиск: раздел, хост, шаблон...")
        palBox.PackStart(entry, false, false, 6)

        // список результатов
        scroll, scerr := gtk.ScrolledWindowNew(nil, nil)
        if scerr != nil || scroll == nil {
                return
        }
        palScroll = scroll
        scroll.SetPolicy(gtk.POLICY_NEVER, gtk.POLICY_AUTOMATIC)
        palBox.PackStart(scroll, true, true, 2)

        lb, lerr := gtk.ListBoxNew()
        if lerr != nil || lb == nil {
                return
        }
        palLB = lb
        lb.SetSelectionMode(gtk.SELECTION_BROWSE)
        lb.SetActivateOnSingleClick(true)
        scroll.Add(lb)

        // подсказка по клавиатуре внизу карточки
        hint := labelNew("↑↓ — навигация   ·   Enter — открыть   ·   Esc — закрыть")
        addClass(hint, "palkind")
        hint.SetHAlign(gtk.ALIGN_START)
        palBox.PackStart(hint, false, false, 2)

        // selClasses — подсветка выбранной строки классом .palrow-selected
        selClasses := func(idx int) {
                for i, r := range palRows {
                        if r == nil {
                                continue
                        }
                        if i == idx {
                                addClass(r, "palrow-selected")
                        } else {
                                removeClass(r, "palrow-selected")
                        }
                }
        }

        // scrollToSel — прокрутка списка к выбранной строке (хостов может быть
        // до 40): координата берётся из allocation строки относительно списка.
        scrollToSel := func(idx int) {
                if idx < 0 || idx >= len(palRows) || palRows[idx] == nil {
                        return
                }
                al := palRows[idx].ToWidget().GetAllocation()
                if al == nil {
                        return
                }
                _, y, _, h := al.GetRectangleInt()
                va := palScroll.GetVAdjustment()
                if va == nil || h <= 0 {
                        return
                }
                page := va.GetPageSize()
                if page <= 0 {
                        return
                }
                top, bottom := float64(y), float64(y+h)
                if top < va.GetValue() {
                        va.SetValue(top)
                } else if bottom > va.GetValue()+page {
                        va.SetValue(bottom - page)
                }
        }

        palSetSel = func(idx int) {
                if len(palRows) == 0 {
                        palSel = 0
                        return
                }
                if idx < 0 {
                        idx = 0
                }
                if idx >= len(palRows) {
                        idx = len(palRows) - 1
                }
                palSel = idx
                palLB.SelectRow(palRows[idx])
                selClasses(idx)
                scrollToSel(idx)
        }

        palRebuild = func() {
                for _, r := range palRows {
                        if r != nil {
                                palLB.Remove(r)
                        }
                }
                palRows = palRows[:0]
                palCur = palCur[:0]
                q := ""
                if t, terr := entry.GetText(); terr == nil {
                        q = t
                }
                for _, c := range buildPaletteIndex() {
                        if !paletteFilter(c, q) {
                                continue
                        }
                        r := makePaletteRow(c)
                        if r == nil {
                                continue
                        }
                        palLB.Add(r)
                        r.ShowAll() // v1.27.0: новые строки скрыты по умолчанию
                        palRows = append(palRows, r)
                        palCur = append(palCur, c)
                }
                palSel = 0
                if len(palRows) > 0 {
                        palLB.SelectRow(palRows[0])
                        selClasses(0)
                }
        }

        // activate — выполнить выбранную (или первую) команду и закрыть
        palActivate = func(idx int) {
                if len(palCur) == 0 {
                        return
                }
                if idx < 0 || idx >= len(palCur) {
                        idx = 0 // ничего не выбрано — активировать первый результат
                }
                c := palCur[idx]
                paletteClose() // палитра закрывается до активации команды
                if c.navID != "" {
                        app.activateNav(c.navID)
                }
                if c.ip != "" && app.hostsUI != nil {
                        app.hostsUI.selectHostsByIP([]string{c.ip})
                }
                if c.tpl != "" && app.tplUI != nil {
                        app.tplUI.selectByName(c.tpl)
                }
                if c.run != nil {
                        c.run()
                }
        }

        // пересборка на каждый ввод символа
        entry.Connect("changed", func() { palRebuild() })

        // клик мышью: одиночный клик активирует (SetActivateOnSingleClick),
        // выбор через row-selected синхронизирует классы подсветки
        lb.Connect("row-selected", func() {
                r := lb.GetSelectedRow()
                if r == nil {
                        return
                }
                idx := r.GetIndex()
                if idx >= 0 && idx < len(palRows) {
                        palSel = idx
                        selClasses(idx)
                }
        })
        lb.Connect("row-activated", func() { palActivate(palSel) })

        // клавиатура: строка поиска — основной фокус палитры
        entry.Connect("key-press-event", func(_ *gtk.SearchEntry, ev *gdk.Event) bool {
                ke := gdk.EventKeyNewFromEvent(ev)
                if ke == nil {
                        return false
                }
                switch ke.KeyVal() {
                case gdk.KEY_Escape:
                        paletteClose()
                        return true
                case gdk.KEY_Up:
                        if len(palRows) > 0 {
                                palSetSel((palSel - 1 + len(palRows)) % len(palRows))
                        }
                        return true
                case gdk.KEY_Down:
                        if len(palRows) > 0 {
                                palSetSel((palSel + 1) % len(palRows))
                        }
                        return true
                case gdk.KEY_Return, gdk.KEY_ISO_Enter, gdk.KEY_KP_Enter:
                        // v1.26.0 (доработка Б2.3): Ctrl+Enter на хосте — сразу терминал
                        if palSel >= 0 && palSel < len(palCur) && palCur[palSel].ip != "" &&
                                ke.State()&uint(gdk.CONTROL_MASK) != 0 && app != nil && app.hostsUI != nil {
                                paletteClose()
                                app.hostsUI.selectHostsByIP([]string{palCur[palSel].ip})
                                app.activateNav("multiterm")
                                return true
                        }
                        palActivate(palSel)
                        return true
                }
                return false
        })

        ov.AddOverlay(palBox)
}

// openCommandPalette — открыть палитру команд (Ctrl+K / клик по поиску).
func openCommandPalette() {
        if palBox == nil || palEntry == nil {
                return
        }
        if palVisible {
                // уже открыта — вернуть фокус в строку поиска
                glibIdle(func() { palEntry.GrabFocus() })
                return
        }
        palVisible = true
        palRebuild()
        palDim.SetVisible(true)
        palBox.SetVisible(true)
        // фокус в строку поиска после отрисовки
        glibIdle(func() { palEntry.GrabFocus() })
}

// paletteClose — скрыть палитру (Esc, клик мимо или активация команды).
func paletteClose() {
        if palBox == nil {
                return
        }
        palVisible = false
        palBox.SetVisible(false)
        palDim.SetVisible(false)
}
