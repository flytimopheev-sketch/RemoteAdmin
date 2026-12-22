package main

// host_card.go — карточка компьютера (v1.25.0 «Enterprise Desktop 2.0»).
//
// Страница «hostcard» (ui.go: pages.AddNamed(widget, "hostcard")) открывается
// двойным кликом по хосту в списке (hosts.go, row-activated) через showFor().
// Данные берутся без SSH: статус/группа/среда/заметки — из state.json,
// CPU/RAM/Диск — из кэша монитора (monUI.hist, hostMetricPct). Чего нет —
// честно пишем, что появится после запуска плагина инвентаризации.
//
// Вкладки: Обзор (кольца + «Система»), Оборудование, Программы, История
// (запуски из store.State.Reports), Заметки (GtkTextView, сохранение).

import (
        "fmt"
        "strings"

        "github.com/gotk3/gotk3/cairo"
        "github.com/gotk3/gotk3/glib"
        "github.com/gotk3/gotk3/gtk"
)

// HostCardUI — страница-карточка одного компьютера.
type HostCardUI struct {
        widget     gtk.IWidget
        cur        string        // IP показываемого хоста ("" = хост не выбран)
        headName   *gtk.Label    // большой заголовок — имя хоста
        headSub    *gtk.Label    // «ip · группа»
        headBadges *gtk.Box      // бейджи статуса/среды (перестраиваются)
        pgOverview *gtk.Box      // вкладка «Обзор» (перестраивается)
        pgHw       *gtk.Box      // вкладка «Оборудование»
        pgSoft     *gtk.Box      // вкладка «Программы»
        pgHist     *gtk.Box      // вкладка «История»
        pgNotes    *gtk.Box      // вкладка «Заметки» (постоянная)
        notesTV    *gtk.TextView // поле заметок
        notesFor   string        // для какого IP заполнено поле заметок
}

// newHostCardUI строит всю структуру карточки сразу (с пустым хостом):
// виджет должен существовать к моменту app.pages.AddNamed(..., "hostcard"),
// а showFor вызывается ДО activateNav("hostcard").
func newHostCardUI() *HostCardUI {
        u := &HostCardUI{}
        root := boxNew(gtk.ORIENTATION_VERTICAL, 8)

        // ===== шапка .hchead: имя, подзаголовок, бейджи, кнопки =====
        head := boxNew(gtk.ORIENTATION_HORIZONTAL, 10)
        addClass(head, "hchead")
        titles := boxNew(gtk.ORIENTATION_VERTICAL, 2)
        u.headName = labelNew("Компьютер не выбран")
        addClass(u.headName, "big")
        u.headName.SetXAlign(0)
        titles.PackStart(u.headName, false, false, 0)
        u.headSub = labelNew("Выберите компьютер в списке хостов — двойной клик по строке")
        addClass(u.headSub, "dim")
        u.headSub.SetXAlign(0)
        titles.PackStart(u.headSub, false, false, 0)
        head.PackStart(titles, false, false, 0)
        u.headBadges = boxNew(gtk.ORIENTATION_HORIZONTAL, 6)
        head.PackStart(u.headBadges, false, false, 0)

        // плоские кнопки действий (значок + подпись), справа налево
        mkHeadBtn := func(kind, label, tip string) *gtk.Button {
                b, _ := gtk.ButtonNew()
                addClass(b, "flat")
                hb := boxNew(gtk.ORIENTATION_HORIZONTAL, 5)
                img, _ := gtk.ImageNew()
                setIcon(img, kind, currentPalette().Text, 14)
                registerIcon(img, kind)
                hb.PackStart(img, false, false, 0)
                hb.PackStart(labelNew(label), false, false, 0)
                b.Add(hb)
                b.SetTooltipText(tip)
                return b
        }
        btnEdit := mkHeadBtn("pencil", "Изменить", "Изменить имя, адрес, группу и среду этого хоста")
        btnEdit.Connect("clicked", func() {
                if u.cur == "" {
                        infoDialog(app.window, "Сначала выберите компьютер в списке хостов\n(двойной клик по строке).")
                        return
                }
                if app.hostsUI != nil {
                        app.hostsUI.editHostDialog(u.cur)
                        u.refresh() // имя/группа/среда могли измениться
                }
        })
        btnTerm := mkHeadBtn("term", "Терминал", "Открыть терминал этого хоста на вкладке «Терминалы»")
        btnTerm.Connect("clicked", func() {
                if u.cur == "" {
                        infoDialog(app.window, "Сначала выберите компьютер в списке хостов\n(двойной клик по строке).")
                        return
                }
                // тот же механизм, что и в Журнале (reports.go openTerminalForSelected):
                // хост становится выбранным, вкладка «Терминалы» подключает выделение
                if app.hostsUI != nil {
                        app.hostsUI.selectHostsByIP([]string{u.cur})
                }
                app.activateNav("multiterm")
        })
        btnFiles := mkHeadBtn("folder", "Файлы", "Двухпанельный файловый менеджер (SFTP) для этого хоста")
        btnFiles.Connect("clicked", func() {
                if u.cur != "" && app.hostsUI != nil {
                        app.hostsUI.selectHostsByIP([]string{u.cur})
                }
                app.activateNav("sftp")
        })
        btnBack := mkHeadBtn("menu", "← Хосты", "Вернуться к списку хостов")
        btnBack.Connect("clicked", func() { app.activateNav("hosts") })
        head.PackEnd(btnBack, false, false, 0)
        head.PackEnd(btnFiles, false, false, 0)
        head.PackEnd(btnTerm, false, false, 0)
        head.PackEnd(btnEdit, false, false, 0)
        root.PackStart(head, false, false, 0)

        // ===== notebook с 5 вкладками =====
        nb, _ := gtk.NotebookNew()
        newPage := func(title string) *gtk.Box {
                pg := boxNew(gtk.ORIENTATION_VERTICAL, 8)
                pg.SetMarginTop(10)
                pg.SetMarginBottom(10)
                pg.SetMarginStart(10)
                pg.SetMarginEnd(10)
                sc := scrolled(pg, 0)
                sc.SetVExpand(true)
                nb.AppendPage(sc, labelNew(title))
                return pg
        }
        u.pgOverview = newPage("Обзор")
        u.pgHw = newPage("Оборудование")
        u.pgSoft = newPage("Программы")
        u.pgHist = newPage("История")
        u.pgNotes = newPage("Заметки")

        // вкладка «Заметки» — постоянная (не перестраивается в refresh, чтобы
        // несохранённый текст не пропадал); поле заполняется при смене хоста
        notesCard := NewCard()
        notesCard.PackStart(NewCardTitle("Заметки"), false, false, 0)
        u.notesTV, _ = gtk.TextViewNew()
        u.notesTV.SetWrapMode(gtk.WRAP_WORD)
        nsc := scrolled(u.notesTV, 140)
        nsc.SetVExpand(true)
        notesCard.PackStart(nsc, true, true, 0)
        btnSave := NewPrimaryButton("Сохранить заметку", "doc")
        btnSave.SetTooltipText("Заметка хранится в state.json и видна в поиске сравнения")
        btnSave.Connect("clicked", func() { u.saveNotes() })
        notesCard.PackStart(btnSave, false, false, 0)
        u.pgNotes.PackStart(notesCard, true, true, 0)

        root.PackStart(nb, true, true, 0)
        u.widget = root
        return u
}

// showFor — показать карточку хоста ip (вызывается из hosts.go ДО
// activateNav("hostcard")).
func (u *HostCardUI) showFor(ip string) {
        if u == nil {
                return
        }
        u.cur = ip
        u.refresh()
}

// refresh перерисовывает карточку по u.cur: шапка и вкладки «Обзор»,
// «Оборудование», «Программы», «История» перестраиваются; вкладка «Заметки»
// обновляется только при смене хоста (несохранённые правки не стираются).
func (u *HostCardUI) refresh() {
        if u == nil || u.headName == nil || store == nil {
                return
        }
        var h *HostEntry
        if u.cur != "" {
                h = store.FindHost(u.cur)
        }
        if h == nil {
                u.cur = ""
                u.headName.SetText("Компьютер не выбран")
                u.headSub.SetText("Выберите компьютер в списке хостов — двойной клик по строке")
                u.rebuildBadges(nil)
        } else {
                u.headName.SetText(h.DisplayName())
                sub := h.IP
                if g := strings.TrimSpace(h.Group); g != "" {
                        sub += " · " + g
                }
                u.headSub.SetText(sub)
                u.rebuildBadges(h)
        }
        u.rebuildOverview()
        u.rebuildHw()
        u.rebuildSoft()
        u.rebuildHist()
        if h == nil {
                if u.notesFor != "" {
                        tvSetText(u.notesTV, "")
                        u.notesFor = ""
                }
        } else if u.notesFor != u.cur {
                tvSetText(u.notesTV, h.Notes)
                u.notesFor = u.cur
        }
}

// saveNotes — кнопка «Сохранить заметку» на вкладке «Заметки» (v1.25.0).
func (u *HostCardUI) saveNotes() {
        if u == nil || u.notesTV == nil {
                return
        }
        if u.cur == "" {
                warnDialog(app.window, "Хост не выбран — сохранять некуда")
                return
        }
        h := store.FindHost(u.cur)
        if h == nil {
                warnDialog(app.window, "Хоста больше нет в списке: "+u.cur)
                return
        }
        h.Notes = strings.TrimSpace(tvText(u.notesTV))
        _ = store.Save()
        logf("ok", "Заметка сохранена: %s", u.cur)
}

// rebuildBadges пересобирает бейджи статуса и среды в шапке.
// Цвет статуса: ok→green, warn→yellow, fail→red, run→blue, ""→blue;
// среда: Продакшен→red, Стейдж→yellow, Тест→green.
func (u *HostCardUI) rebuildBadges(h *HostEntry) {
        removeBoxChildren(u.headBadges)
        if h == nil {
                return
        }
        cls := "blue"
        switch h.Status {
        case "ok":
                cls = "green"
        case "warn":
                cls = "yellow"
        case "fail":
                cls = "red"
        }
        u.headBadges.PackStart(NewBadge(statusWord(h.Status), cls), false, false, 0)
        switch h.Env {
        case "Продакшен":
                u.headBadges.PackStart(NewBadge(h.Env, "red"), false, false, 0)
        case "Стейдж":
                u.headBadges.PackStart(NewBadge(h.Env, "yellow"), false, false, 0)
        case "Тест":
                u.headBadges.PackStart(NewBadge(h.Env, "green"), false, false, 0)
        }
        u.headBadges.ShowAll()
}

// rebuildOverview — вкладка «Обзор»: три кольца CPU/RAM/Диск из кэша
// монитора (без SSH; «нет данных» = 0 и прочерк) и карточка «Система».
func (u *HostCardUI) rebuildOverview() {
        if u.pgOverview == nil {
                return
        }
        removeBoxChildren(u.pgOverview)
        if u.cur == "" {
                u.pgOverview.PackStart(cardEmptyMsg("",
                        "Компьютер не выбран.\nДвойной клик по строке в списке хостов откроет его карточку."), true, true, 0)
                u.pgOverview.ShowAll()
                return
        }
        row := boxNew(gtk.ORIENTATION_HORIZONTAL, 10)
        for _, m := range []struct{ key, caption string }{
                {"cpu", "Процессор"},
                {"ram", "Память"},
                {"disk", "Диск"},
        } {
                card := NewCard()
                da, _ := gtk.DrawingAreaNew()
                da.SetSizeRequest(96, 96)
                da.SetHAlign(gtk.ALIGN_CENTER)
                kind := m.key
                da.Connect("draw", func(_ *gtk.DrawingArea, ctx *cairo.Context) bool {
                        drawMetricRing(ctx, da, kind, u.cur)
                        return true
                })
                card.PackStart(da, false, false, 4)
                l := labelNew(m.caption)
                addClass(l, "dim")
                l.SetHAlign(gtk.ALIGN_CENTER)
                card.PackStart(l, false, false, 2)
                row.PackStart(card, true, true, 0)
        }
        u.pgOverview.PackStart(row, false, false, 0)

        // «Система»: поля из state.json — без обращений по SSH
        sysCard := NewCard()
        sysCard.PackStart(NewCardTitle("Система"), false, false, 0)
        g := mkGrid()
        rowN := 0
        add := func(caption, value string) {
                cl := labelNew(caption)
                addClass(cl, "dim")
                cl.SetXAlign(0)
                vl := labelNew(value)
                vl.SetXAlign(0)
                vl.SetLineWrap(true)
                g.attach(cl, 0, rowN, 1, 1)
                g.attach(vl, 1, rowN, 1, 1)
                rowN++
        }
        if h := store.FindHost(u.cur); h != nil {
                fav := "нет"
                if h.Fav {
                        fav = "да"
                }
                env := h.Env
                if env == "" {
                        env = "—"
                }
                add("Имя", h.DisplayName())
                add("IP-адрес", h.IP)
                add("Группа", h.Group)
                add("Среда", env)
                add("Статус", statusWord(h.Status))
                add("Избранное", fav)
        }
        sysCard.PackStart(g.w, false, false, 2)
        u.pgOverview.PackStart(sysCard, false, false, 0)
        u.pgOverview.ShowAll()
}

// drawMetricRing — кольцо-индикатор загрузки (GtkDrawingArea, cairo):
// фоновое кольцо, дуга значения и процент в центре. Данные читаются из
// кэша монитора (hostMetricPct) в момент отрисовки — nil-safe.
func drawMetricRing(ctx *cairo.Context, da *gtk.DrawingArea, kind, ip string) {
        w := float64(da.GetAllocatedWidth())
        h := float64(da.GetAllocatedHeight())
        if w < 20 || h < 20 {
                return
        }
        cpu, ram, disk, ok := hostMetricPct(ip)
        pct := 0.0
        switch kind {
        case "ram":
                pct = ram
        case "disk":
                pct = disk
        default:
                pct = cpu
        }
        p := currentPalette()
        color := p.Ok
        switch {
        case pct >= 85:
                color = p.Danger
        case pct >= 60:
                color = p.Warn
        }
        cx, cy := w/2, h/2
        // NB: в пакете есть собственный min(a, b int) — builtin-обобщение
        // недоступно; радиус считаем вручную во float64.
        r := cx
        if cy < r {
                r = cy
        }
        r -= 8
        if r < 10 {
                r = 10
        }
        // фоновое кольцо
        ctx.SetLineWidth(7)
        ctx.SetSourceRGBA(hexToRGBA(a(p.Border, 0.55)))
        ctx.Arc(cx, cy, r, 0, 2*pi)
        ctx.Stroke()
        // дуга значения (сверху по часовой, от 12 часов)
        if ok && pct > 0 {
                ctx.SetSourceRGBA(hexToRGBA(color))
                if pct >= 100 {
                        ctx.Arc(cx, cy, r, 0, 2*pi)
                } else {
                        ctx.ArcNegative(cx, cy, r, -pi/2, -pi/2+(2*pi*pct/100))
                }
                ctx.Stroke()
        }
        // процент в центре
        ctx.SetSourceRGBA(hexToRGBA(p.Text))
        ctx.SetFontSize(13)
        txt := "нет данных"
        if ok {
                txt = fmt.Sprintf("%.0f%%", pct)
        }
        ext := ctx.TextExtents(txt)
        ctx.MoveTo(cx-ext.Width/2, cy+ext.Height/2)
        ctx.ShowText(txt)
}

// rebuildHw — вкладка «Оборудование»: показатели из кэша монитора +
// честная пометка, что полный снимок появится после плагина инвентаризации
// (данных о железе в модели нет — не выдумываем).
func (u *HostCardUI) rebuildHw() {
        if u.pgHw == nil {
                return
        }
        removeBoxChildren(u.pgHw)
        if u.cur == "" {
                u.pgHw.PackStart(cardEmptyMsg("", "Компьютер не выбран."), true, true, 0)
                u.pgHw.ShowAll()
                return
        }
        card := NewCard()
        card.PackStart(NewCardTitle("Текущие показатели"), false, false, 0)
        cpu, ram, disk, ok := hostMetricPct(u.cur)
        val := func(v float64) string {
                if !ok {
                        return "—"
                }
                return fmt.Sprintf("%.0f%%", v)
        }
        g := mkGrid()
        rowN := 0
        pair := func(caption, value string) {
                cl := labelNew(caption)
                addClass(cl, "dim")
                cl.SetXAlign(0)
                vl := labelNew(value)
                vl.SetXAlign(0)
                g.attach(cl, 0, rowN, 1, 1)
                g.attach(vl, 1, rowN, 1, 1)
                rowN++
        }
        pair("Загрузка CPU", val(cpu))
        pair("Занято памяти (RAM)", val(ram))
        pair("Заполненность диска", val(disk))
        card.PackStart(g.w, false, false, 2)
        if !ok {
                l := labelNew("Метрики появятся после первого опроса на вкладке «Мониторинг».")
                addClass(l, "rahint")
                l.SetXAlign(0)
                l.SetLineWrap(true)
                card.PackStart(l, false, false, 4)
        }
        hint := labelNew("Аппаратный снимок появится после запуска плагина инвентаризации на этом хосте.")
        addClass(hint, "rahint")
        hint.SetXAlign(0)
        hint.SetLineWrap(true)
        card.PackStart(hint, false, false, 4)
        u.pgHw.PackStart(card, false, false, 0)
        u.pgHw.ShowAll()
}

// rebuildSoft — вкладка «Программы»: пустое состояние до появления снимка
// установленного ПО (плагин инвентаризации).
func (u *HostCardUI) rebuildSoft() {
        if u.pgSoft == nil {
                return
        }
        removeBoxChildren(u.pgSoft)
        if u.cur == "" {
                u.pgSoft.PackStart(cardEmptyMsg("", "Компьютер не выбран."), true, true, 0)
                u.pgSoft.ShowAll()
                return
        }
        card := NewCard()
        card.PackStart(NewCardTitle("Установленное ПО"), false, false, 0)
        empty := labelNew("Снимок установленного ПО появится после запуска плагина инвентаризации на этом хосте.")
        addClass(empty, "raempty")
        empty.SetXAlign(0)
        empty.SetLineWrap(true)
        card.PackStart(empty, false, false, 6)
        hint := labelNew("Запустить: вкладка «Плагины» → плагин инвентаризации → этот хост.")
        addClass(hint, "rahint")
        hint.SetXAlign(0)
        hint.SetLineWrap(true)
        card.PackStart(hint, false, false, 2)
        u.pgSoft.PackStart(card, false, false, 0)
        u.pgSoft.ShowAll()
}

// rebuildHist — вкладка «История»: запуски задач на этом хосте из
// store.State.Reports (новые сверху, до 30 строк). Пусто — raempty.
func (u *HostCardUI) rebuildHist() {
        if u.pgHist == nil {
                return
        }
        removeBoxChildren(u.pgHist)
        if u.cur == "" {
                u.pgHist.PackStart(cardEmptyMsg("", "Компьютер не выбран."), true, true, 0)
                u.pgHist.ShowAll()
                return
        }
        // свежие записи — в конце слайса; берём с конца до 30 совпадений
        var rows []ReportEntry
        for i := len(store.State.Reports) - 1; i >= 0 && len(rows) < 30; i-- {
                if store.State.Reports[i].Host == u.cur {
                        rows = append(rows, store.State.Reports[i])
                }
        }
        if len(rows) == 0 {
                u.pgHist.PackStart(cardEmptyMsg("История запусков",
                        "Запусков на этом хосте пока не было."), true, true, 0)
                u.pgHist.ShowAll()
                return
        }
        p := currentPalette()
        tv, st := makeTreeM([]string{"Время", "Задача", "Статус"},
                []glib.Type{glib.TYPE_STRING, glib.TYPE_STRING, glib.TYPE_STRING},
                map[int]bool{2: true})
        if tv == nil || st == nil {
                return
        }
        for _, r := range rows {
                color, word := p.Dim, r.Status
                switch r.Status {
                case "OK":
                        color, word = p.Ok, "Успех"
                case "FAIL":
                        color, word = p.Danger, "Ошибка"
                case "WARN":
                        color, word = p.Warn, "Предупреждение"
                }
                mk := fmt.Sprintf("<span foreground=\"%s\">● %s</span>", color, xmlEscapeStr(word))
                iter := st.Append()
                _ = st.Set(iter, []int{0, 1, 2},
                        []interface{}{r.Time, r.Task, mk})
        }
        sel, _ := tv.GetSelection()
        sel.SetMode(gtk.SELECTION_SINGLE)
        sc := scrolled(tv, 0)
        sc.SetVExpand(true)
        u.pgHist.PackStart(sc, true, true, 0)
        u.pgHist.ShowAll()
}

// cardEmptyMsg — карточка с текстом пустого состояния (raempty).
func cardEmptyMsg(title, text string) *gtk.Box {
        card := NewCard()
        if title != "" {
                card.PackStart(NewCardTitle(title), false, false, 0)
        }
        l := labelNew(text)
        addClass(l, "raempty")
        l.SetXAlign(0)
        l.SetLineWrap(true)
        card.PackStart(l, false, false, 6)
        return card
}

// removeBoxChildren удаляет всех детей контейнера (паттерн webpanels.go).
func removeBoxChildren(b *gtk.Box) {
        if b == nil {
                return
        }
        b.GetChildren().Foreach(func(item interface{}) {
                if w, ok := item.(*gtk.Widget); ok {
                        b.Remove(w)
                }
        })
}
