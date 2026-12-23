package main

import (
        "fmt"
        "os"
        "path/filepath"
        "sort"
        "strconv"
        "strings"

        "github.com/gotk3/gotk3/gdk"
        "github.com/gotk3/gotk3/glib"
        "github.com/gotk3/gotk3/gtk"
)

// HostsUI holds the left panel: groups + host list + quick actions.
type HostsUI struct {
        widget       gtk.IWidget
        search       *gtk.SearchEntry
        favOnlyC     *gtk.CheckButton
        favOnly      bool
        statusCombo  *gtk.ComboBoxText // v1.22.0: фильтр по статусу (Онлайн/Недоступен/Не проверялся)
        statusFilter string            // "", "ok", "fail", "run", "none", "warn" (v1.25.0: +warn «Проблемные»)
        sortCol      int               // v1.22.0: сортировка по клику на заголовок (-1=естественный, 0=имя, 1=группа)
        sortAsc      bool              // направление сортировки
        hostTree     *gtk.TreeView
        hostStore    *gtk.ListStore
        groupTree    *gtk.TreeView
        groupStore   *gtk.ListStore
        filter       string
        addEntry     *gtk.Entry
        lastGroup    string // последняя выбранная группа (для восстановления сессии)
        ckSync       bool   // v1.23.0: защита от зацикливания при синхронизации чекбоксов
        // v1.25.0: плавающая панель выделения + меню «Колонки»
        selReveal *gtk.Revealer                 // панель «Выбрано: N» под списком хостов
        selLbl    *gtk.Label                    // подпись «Выбрано: N»
        colRefs   map[string]*gtk.TreeViewColumn // ключ колонки -> колонка дерева (меню «Колонки»)
}

// host store columns
const (
        HCOL_STATUS = 0 // v1.23.0: Pango-markup «цветная точка» статуса
        HCOL_DISP   = 1 // «Хост»: имя (жирным) + IP — markup
        HCOL_IP     = 2 // реальный адрес (скрытая колонка)
        HCOL_GROUP  = 3 // группа (видимая)
        HCOL_COLOR  = 4 // цвет статуса (скрытая, для совместимости)
        HCOL_TAGS   = 5 // метки (скрытая — показываются в подсказке строки)
        HCOL_FAV    = 6 // ★ избранное — видимая
        HCOL_SEL    = 7 // v1.23.0: чекбокс выбора строки (bool, видимая первая)
        HCOL_TIP    = 8 // v1.23.0: текст подсказки строки (статус/метки/среда)
)

// group store columns
const (
        GCOL_NAME  = 0 // Pango-markup: цветная точка + имя
        GCOL_COUNT = 1
        GCOL_RAW   = 2 // скрытая колонка с «чистым» именем группы
)

// groupPalette — цвета, которыми подсвечиваются группы (детерминированно
// по имени: одна и та же группа всегда одного цвета в любом списке).
var groupPalette = []string{
        "#3b82f6", "#10b981", "#f59e0b", "#ef4444", "#8b5cf6", "#14b8a6",
        "#f472b6", "#0ea5e9", "#84cc16", "#f97316", "#6366f1", "#d946ef",
}

// groupColor возвращает стабильный цвет группы по её имени.
func groupColor(name string) string {
        if name == "Общие" {
                return "#94a3b8"
        }
        sum := 0
        for _, r := range name {
                sum = (sum*31 + int(r)) & 0x7fffffff
        }
        return groupPalette[sum%len(groupPalette)]
}

func newHostsUI() *HostsUI {
        u := &HostsUI{}
        root := boxNew(gtk.ORIENTATION_HORIZONTAL, 8)

        // ===== left: groups =====
        leftCard, leftBox := cardBox("Группы")
        leftBox.SetSizeRequest(180, -1)

        u.groupTree, u.groupStore = makeTreeM([]string{"Группа", "Всего", ""},
                []glib.Type{glib.TYPE_STRING, glib.TYPE_STRING, glib.TYPE_STRING}, map[int]bool{0: true})
        hideCol(u.groupTree, GCOL_RAW)
        sel, _ := u.groupTree.GetSelection()
        sel.SetMode(gtk.SELECTION_SINGLE)
        sel.Connect("changed", func() { u.refreshHostList() })
        sg, _ := gtk.ScrolledWindowNew(nil, nil)
        sg.SetPolicy(gtk.POLICY_AUTOMATIC, gtk.POLICY_AUTOMATIC)
        sg.Add(u.groupTree)
        sg.SetVExpand(true)
        leftBox.PackStart(sg, true, true, 0)

        gbtns := boxNew(gtk.ORIENTATION_HORIZONTAL, 3)
        btnAddGroup := buttonNew("Новая группа")
        btnAddGroup.Connect("clicked", func() {
                name, ok := entryDialog(app.window, "Новая группа", "Имя группы", "")
                if !ok {
                        return
                }
                name = strings.TrimSpace(name)
                if name == "" {
                        return
                }
                if err := store.AddGroup(name); err != nil {
                        warnDialog(app.window, err.Error())
                        return
                }
                _ = store.Save()
                u.refreshAll()
                // select the fresh group so hosts added next land in it
                u.selectGroup(name)
                logf("ok", "➕ Группа «%s» создана (перетащите хосты или добавьте их при выбранной группе)", name)
        })
        btnRenGroup := buttonNew("✎")
        btnRenGroup.SetTooltipText("Переименовать выбранную группу")
        btnRenGroup.Connect("clicked", func() { u.renameSelectedGroup() })
        btnDelGroup := buttonNew("🗑")
        btnDelGroup.SetTooltipText("Удалить группу (хосты → Общие)")
        btnDelGroup.Connect("clicked", func() {
                g, ok := u.selectedGroup()
                if !ok {
                        return
                }
                if g == "Общие" {
                        warnDialog(app.window, "Системную группу «Общие» удалить нельзя")
                        return
                }
                if !confirmDialog(app.window, "Удалить группу «"+g+"»? Хосты будут перемещены в «Общие».") {
                        return
                }
                for i := range store.State.Hosts {
                        if store.State.Hosts[i].Group == g {
                                store.State.Hosts[i].Group = "Общие"
                        }
                }
                store.RemoveGroup(g)
                _ = store.Save()
                u.refreshAll()
                logf("ok", "🗑 Группа «%s» удалена (хосты перемещены в «Общие»)", g)
        })
        gbtns.PackStart(btnAddGroup, true, true, 0)
        gbtns.PackStart(btnRenGroup, false, false, 0)
        gbtns.PackStart(btnDelGroup, false, false, 0)
        leftBox.PackStart(gbtns, false, false, 0)

        hint := labelNew("↷ Перетащите хост на группу")
        scH, _ := hint.GetStyleContext()
        scH.AddClass("ramuted")
        hint.SetXAlign(0)
        hint.SetLineWrap(true)
        hint.SetSizeRequest(160, -1)
        leftBox.PackStart(hint, false, false, 2)

        // DnD: groups accept host IPs.
        // NB: COPY only — with ACTION_MOVE GtkTreeView's default drag-data-delete
        // handler removes rows from the source ListStore AFTER our handler has
        // cleared and refilled it (stale path), which corrupts the C model and
        // crashes the app (GC-timing dependent, see user report).
        te, _ := gtk.TargetEntryNew("text/plain", gtk.TARGET_SAME_APP, 0)
        teVal := *te
        u.groupTree.DragDestSet(gtk.DEST_DEFAULT_HIGHLIGHT|gtk.DEST_DEFAULT_MOTION, []gtk.TargetEntry{teVal}, gdk.ACTION_COPY)
        // The row highlighted during motion (what the user SEES) is what the
        // drop uses. Resolving the row again from the drop-event coordinates
        // proved unreliable, so drag-motion records the path here.
        var dragDestPath *gtk.TreePath
        u.groupTree.Connect("drag-motion", func(_ *gtk.TreeView, ctx *gdk.DragContext, x, y int, tm uint32) bool {
                // Returning true with DEST_DEFAULT_MOTION makes GTK call
                // gdk_drag_status(COPY) (the actions from DragDestSet) —
                // without this the drop is rejected.
                path := treeViewDestRowAtPos(u.groupTree, x, y)
                if os.Getenv("RA_DEBUG") != "" {
                        s := "none"
                        if path != nil {
                                s = path.String()
                        }
                        fmt.Printf("[dnd] motion (%d,%d) dest-path=%s\n", x, y, s)
                }
                if path != nil {
                        u.groupTree.SetDragDestRow(path, gtk.TREE_VIEW_DROP_INTO_OR_AFTER)
                        dragDestPath = path
                        return true
                }
                u.groupTree.SetDragDestRow(nil, gtk.TREE_VIEW_DROP_INTO_OR_AFTER)
                dragDestPath = nil
                return false
        })
        u.groupTree.Connect("drag-drop", func(tv *gtk.TreeView, ctx *gdk.DragContext, x, y int, tm uint32) bool {
                dbg(fmt.Sprintf("[dnd] drag-drop (%d,%d)", x, y))
                // gotk3 does not wrap gtk_drag_get_data and its automatic
                // DEST_DEFAULT_DROP path never delivers data in practice, so
                // request the selection explicitly.
                dragGetData(tv, ctx, gdk.GdkAtomIntern("text/plain", false), tm)
                return true
        })
        u.groupTree.Connect("drag-data-received", func(_ *gtk.TreeView, ctx *gdk.DragContext, x, y int, data *gtk.SelectionData, info uint, tm uint32) {
                dbg(fmt.Sprintf("[dnd] drag-data-received (%d,%d)", x, y))
                txt := data.GetText()
                dbg(fmt.Sprintf("[dnd]   text=%q", txt))
                if txt == "" {
                        return
                }
                dragFinish(ctx, true, false, tm)
                path := dragDestPath
                // Extract everything we need and defer the model mutation:
                // no ListStore changes are allowed while the DnD machinery
                // is still walking the trees.
                glibIdle(func() { u.applyHostMove(txt, path, x, y) })
        })

        // ===== middle: hosts =====
        midCard, midBox := cardBox("Список хостов")

        searchRow := boxNew(gtk.ORIENTATION_HORIZONTAL, 4)
        u.search, _ = gtk.SearchEntryNew()
        u.search.SetPlaceholderText("Поиск: имя, адрес, группа, метка…")
        // v1.13.1: без width-chars минимальная ширина entry = ширина
        // всего placeholder (~490 px) — страница «Хосты» требовала 1355 px
        // и GtkStack обрезал ВСЕ вкладки при узком окне. 16 символов:
        // минимум ~160 px, а при расширении строки entry всё равно
        // растягивается (expand=true) и placeholder виден целиком.
        u.search.SetWidthChars(16)
        // v1.25.0: умные токены фильтра — подсказка прямо в поле поиска
        u.search.SetTooltipText("Свободный текст — имя/IP/группа/метка. Токены через пробел (все должны совпасть):\n" +
                "status:online · status:offline · status:problem — по статусу;\n" +
                "cpu:>50 · cpu:<20 · ram:>80 · ram:<30 · disk:>90 · disk:<10 — метрики из кэша Мониторинга;\n" +
                "group:web — группа; os:ubuntu — метки/имя/группа; fav:yes / fav:no — избранные.")
        u.search.Connect("changed", func() {
                u.filter = strings.ToLower(entText(&u.search.Entry))
                u.refreshHostList()
        })
        searchRow.PackStart(u.search, true, true, 0)
        u.favOnlyC, _ = gtk.CheckButtonNewWithLabel("★")
        u.favOnlyC.SetTooltipText("Показывать только избранные хосты")
        u.favOnlyC.Connect("toggled", func() {
                u.favOnly = u.favOnlyC.GetActive()
                u.refreshHostList()
        })
        searchRow.PackStart(u.favOnlyC, false, false, 0)
        // v1.22.0: фильтр статуса прямо в списке — Онлайн / Недоступен /
        // В работе / Не проверялся (точки статусов обновляются после
        // Ping/запусков задач)
        u.statusCombo, _ = gtk.ComboBoxTextNew()
        u.statusCombo.AppendText("Все статусы")
        u.statusCombo.AppendText("● Онлайн")
        u.statusCombo.AppendText("● Недоступен")
        u.statusCombo.AppendText("◐ В работе")
        u.statusCombo.AppendText("○ Не проверялся")
        // v1.25.0: пункт «Проблемные» (warn) — им пользуется ApplyStatusFilter
        // (контракт для страницы «Обзор»); индекс 5 в обработчике ниже.
        u.statusCombo.AppendText("● Проблемные")
        u.statusCombo.SetActive(0)
        u.statusCombo.SetTooltipText("Фильтр списка по статусу хоста (обновляется после Ping и запусков)")
        u.statusCombo.Connect("changed", func() {
                switch u.statusCombo.GetActive() {
                case 1:
                        u.statusFilter = "ok"
                case 2:
                        u.statusFilter = "fail"
                case 3:
                        u.statusFilter = "run"
                case 4:
                        u.statusFilter = "none"
                case 5: // v1.25.0: warn — «Есть замечания»
                        u.statusFilter = "warn"
                default:
                        u.statusFilter = ""
                }
                u.refreshHostList()
        })
        searchRow.PackStart(u.statusCombo, false, false, 0)
        midBox.PackStart(searchRow, false, false, 0)

        // v1.22.0: массовый выбор — кнопки «Выбрать все» и «Снять выделение»
        // (дублируются горячими клавишами Ctrl+A и Esc на списке хостов)
        selRow := boxNew(gtk.ORIENTATION_HORIZONTAL, 4)
        btnSelAll := buttonNew("Выбрать все")
        addClass(btnSelAll, "actbtn")
        btnSelAll.SetTooltipText("Отметить все хосты в списке (учитывая фильтр и группу) — Ctrl+A")
        btnSelAll.Connect("clicked", func() {
                if sel, err := u.hostTree.GetSelection(); err == nil {
                        sel.SelectAll()
                }
        })
        btnSelNone := buttonNew("Снять выделение")
        addClass(btnSelNone, "actbtn")
        btnSelNone.SetTooltipText("Снять отметку со всех хостов — Esc")
        btnSelNone.Connect("clicked", func() {
                if sel, err := u.hostTree.GetSelection(); err == nil {
                        sel.UnselectAll()
                }
        })
        selRow.PackStart(btnSelAll, false, false, 0)
        selRow.PackStart(btnSelNone, false, false, 0)

        // v1.25.0: кнопка «Колонки» — меню видимости колонок таблицы
        // (gtk.MenuButton с gtk.Menu из gtk.CheckMenuItem). Сами пункты
        // добавляются в buildColsMenu ПОСЛЕ построения дерева хостов —
        // нужны ссылки на колонки. Видимость сохраняется в
        // Settings.HostCols (список видимых ключей); пустой список =
        // все колонки видны.
        colBtn, colErr := gtk.MenuButtonNew()
        if colErr == nil && colBtn != nil {
                colBtn.SetLabel("Колонки")
                addClass(colBtn, "actbtn")
                colBtn.SetTooltipText("Какие колонки показывать в таблице хостов")
                selRow.PackStart(colBtn, false, false, 0)
        }
        midBox.PackStart(selRow, false, false, 0)

        u.hostTree, u.hostStore = makeHostTree(func(pathStr string) {
                // v1.23.0: клик по чекбоксу = выделить/снять выделение строки —
                // чекбоксы и подсветка строк всегда согласованы
                m, ok := treeModelOf(u.hostTree)
                if !ok {
                        return
                }
                path, err := gtk.TreePathNewFromString(pathStr)
                if err != nil {
                        return
                }
                iter, err := m.GetIter(path)
                if err != nil {
                        return
                }
                sel, err2 := u.hostTree.GetSelection()
                if err2 != nil {
                        return
                }
                if sel.IterIsSelected(iter) {
                        sel.UnselectIter(iter)
                } else {
                        sel.SelectIter(iter)
                }
        })
        // v1.25.0: ссылки на переключаемые колонки (меню «Колонки») и
        // восстановление сохранённой видимости. Порядок колонок дерева
        // фиксирован (см. makeHostTree): 0=чекбокс, 1=статус, 2=Хост,
        // 3=IP(скр.), 4=Группа, 5=цвет(скр.), 6=★. Служебные (IP, цвет)
        // в меню не входят.
        u.colRefs = map[string]*gtk.TreeViewColumn{
                "status": u.hostTree.GetColumn(1),
                "host":   u.hostTree.GetColumn(2),
                "group":  u.hostTree.GetColumn(4),
                "fav":    u.hostTree.GetColumn(6),
        }
        u.applyHostCols()
        if colBtn != nil {
                u.buildColsMenu(colBtn)
        }
        // v1.23.0: подсказка строки — статус/группа/среда/метки (раньше
        // статус был виден только «маленькой точкой в колонке Группа»)
        u.hostTree.Connect("query-tooltip", func(tv *gtk.TreeView, x, y int, kb bool, tip *gtk.Tooltip) bool {
                path, _, _, _, ok := tv.GetPathAtPos(x, y)
                if !ok || path == nil {
                        return false
                }
                m, ok2 := treeModelOf(tv)
                if !ok2 {
                        return false
                }
                iter, err := m.GetIter(path)
                if err != nil {
                        return false
                }
                tipTxt := iterGetString(m, iter, HCOL_TIP)
                if tipTxt == "" {
                        return false
                }
                tip.SetMarkup(tipTxt)
                tv.SetTooltipRow(tip, path)
                return true
        })
        // v1.22.0 (дорожная карта, P1): сортировка списка кликом по заголовкам
        // «Хост» (колонка 1) и «Группа» (колонка 3); повторный клик меняет
        // направление. Индикатор направления — стрелка в заголовке.
        u.sortCol, u.sortAsc = -1, true
        u.hostTree.SetHeadersClickable(true)
        u.hostTree.SetHeadersVisible(true)
        // v1.23.0: позиции видимых колонок сместились (впереди чекбокс):
        // 0=чекбокс, 1=статус, 2=Хост, 3=IP(скр.), 4=Группа, 5=цвет(скр.), 6=★
        sortTitles := map[int]string{2: "Хост", 4: "Группа"}
        clickCol := map[int]int{2: 0, 4: 1} // индекс колонки дерева -> sortCol
        ci := 0
        for c := u.hostTree.GetColumns(); c != nil; c = c.Next() {
                col, ok := c.Data().(*gtk.TreeViewColumn)
                idx := ci
                ci++
                if !ok || col == nil {
                        continue
                }
                if _, wants := sortTitles[idx]; wants {
                        cc := col
                        cc.Connect("clicked", func() {
                                sc := clickCol[idx]
                                if u.sortCol == sc && u.sortAsc {
                                        u.sortAsc = false
                                } else {
                                        u.sortCol = sc
                                        u.sortAsc = true
                                }
                                u.updateSortTitles()
                                u.refreshHostList()
                        })
                }
        }
        selH, _ := u.hostTree.GetSelection()
        selH.SetMode(gtk.SELECTION_MULTIPLE)
        // выбор хостов мгновенно отражается в строке цели плейбука;
        // v1.23.0: чекбоксы синхронизируются ПРЯМО (без glibIdle) — сигнал
        // changed и так приходит в главном потоке, а отложенный запуск
        // не срабатывает, пока main loop занят (autotest SelectAll)
        selH.Connect("changed", func() {
                u.syncSelCheckboxes()
                glibIdle(func() {
                        if app != nil && app.pbUI != nil {
                                app.pbUI.refreshTargetLine()
                        }
                })
        })

        // v1.25.0: двойной клик — карточка компьютера. Редактирование
        // осталось на кнопке «Изменить» и внутри самой карточки. Обработчик
        // не конфликтует с чекбоксами (CellRendererToggle «toggled» срабатывает
        // раньше и не активирует строку) и с DnD (перетаскивание начинается
        // с button-press, активация — по отпусканию без сдвига).
        u.hostTree.Connect("row-activated", func(_ *gtk.TreeView, path *gtk.TreePath, _ *gtk.TreeViewColumn) {
                if m, ok := treeModelOf(u.hostTree); ok {
                        if iter, err := m.GetIter(path); err == nil {
                                ip := iterGetString(m, iter, HCOL_IP)
                                if ip == "" {
                                        return
                                }
                                if app != nil && app.cardUI != nil {
                                        app.cardUI.showFor(ip)
                                }
                                app.activateNav("hostcard")
                        }
                }
        })

        // Delete key removes selected hosts; v1.22.0: Ctrl+A — выбрать все,
        // Esc — снять выделение, Enter — перейти к терминалам
        u.hostTree.Connect("key-press-event", func(_ *gtk.TreeView, ev *gdk.Event) bool {
                ke := gdk.EventKeyNewFromEvent(ev)
                switch ke.KeyVal() {
                case gdk.KEY_Delete:
                        u.deleteSelected()
                        return true
                case gdk.KEY_A, gdk.KEY_a, gdk.KEY_Cyrillic_ef:
                        // v1.27.0: Ctrl+A «выбрать все» — и в русской раскладке,
                        // где клавиша A даёт кириллическое «ф» (KEY_Cyrillic_ef)
                        if ke.State()&gdk.CONTROL_MASK != 0 {
                                if sel, err := u.hostTree.GetSelection(); err == nil {
                                        sel.SelectAll()
                                }
                                return true
                        }
                case gdk.KEY_Escape:
                        if sel, err := u.hostTree.GetSelection(); err == nil {
                                sel.UnselectAll()
                        }
                        return true
                case gdk.KEY_Return, gdk.KEY_KP_Enter:
                        // Enter — открыть терминалы для отмеченных хостов
                        if len(u.selectedHosts()) > 0 {
                                app.activateNav("multiterm")
                                return true
                        }
                }
                return false
        })

        // DnD source: selected IPs (COPY only, see comment above).
        // NB: GtkTreeView applies the pressed row's selection on RELEASE, so a
        // drag started immediately after a press carries an empty selection —
        // fall back to the row under the press point.
        var dragPressX, dragPressY = -1, -1
        u.hostTree.Connect("button-press-event", func(_ *gtk.TreeView, ev *gdk.Event) bool {
                be := gdk.EventButtonNewFromEvent(ev)
                dragPressX, dragPressY = int(be.X()), int(be.Y())
                return false
        })
        u.hostTree.DragSourceSet(gdk.BUTTON1_MASK, []gtk.TargetEntry{teVal}, gdk.ACTION_COPY)
        u.hostTree.Connect("drag-begin", func(_ *gtk.TreeView, ctx *gdk.DragContext) {
                dbg("[dnd] drag-begin")
        })
        u.hostTree.Connect("drag-data-get", func(_ *gtk.TreeView, ctx *gdk.DragContext, data *gtk.SelectionData, info uint, tm uint32) {
                dbg("[dnd] drag-data-get (source)")
                ips := u.selectedHosts()
                dbg(fmt.Sprintf("[dnd]   selected=%v press=(%d,%d)", ips, dragPressX, dragPressY))
                if len(ips) == 0 && dragPressX >= 0 {
                        path, _, _, _, ok := u.hostTree.GetPathAtPos(dragPressX, dragPressY)
                        dbg(fmt.Sprintf("[dnd]   fallback GetPathAtPos(%d,%d) ok=%v path=%v", dragPressX, dragPressY, ok, path))
                        if ok && path != nil {
                                if m, ok2 := treeModelOf(u.hostTree); ok2 {
                                        iter, err := m.GetIter(path)
                                        dbg(fmt.Sprintf("[dnd]   GetIter err=%v", err))
                                        if err == nil {
                                                ips = append(ips, iterGetString(m, iter, HCOL_IP))
                                        }
                                } else {
                                        dbg("[dnd]   treeModelOf failed")
                                }
                        }
                }
                if len(ips) == 0 {
                        // NB: gotk3's SelectionData.SetText panics on an empty
                        // string (&text[0]); an empty drag (press on free space
                        // below the rows) must simply carry no data.
                        return
                }
                data.SetText(strings.Join(ips, "\n"))
        })

        sh, _ := gtk.ScrolledWindowNew(nil, nil)
        sh.SetPolicy(gtk.POLICY_AUTOMATIC, gtk.POLICY_AUTOMATIC)
        sh.Add(u.hostTree)
        sh.SetVExpand(true)
        midBox.PackStart(sh, true, true, 0)

        // v1.25.0: плавающая панель выделения — gtk.Revealer под таблицей
        // хостов. Появляется (reveal_child), когда отмечен хотя бы один хост:
        // быстрые действия над выбором не требуют поиска кнопок на вкладке
        // «Действия». Обновляется из syncSelCheckboxes (updateSelBar).
        selBar := boxNew(gtk.ORIENTATION_HORIZONTAL, 6)
        addClass(selBar, "selbar")
        u.selLbl = labelNew("Выбрано: 0")
        selBar.PackStart(u.selLbl, false, false, 0)
        mkSelBtn := func(label, tip string, danger bool, fn func()) *gtk.Button {
                b := buttonNew(label)
                b.SetTooltipText(tip)
                if danger {
                        addClass(b, "destructive")
                } else {
                        addClass(b, "actbtn")
                }
                b.Connect("clicked", func() { fn() })
                return b
        }
        selBar.PackStart(mkSelBtn("Терминалы", "Открыть мульти-терминалы для отмеченных хостов", false,
                func() { app.activateNav("multiterm") }), false, false, 0)
        selBar.PackStart(mkSelBtn("Плейбук", "Перейти к плейбуку — отмеченные хосты станут целью", false,
                func() { app.activateNav("playbook") }), false, false, 0)
        selBar.PackStart(mkSelBtn("Сравнить", "Сравнить отмеченные компьютеры по параметрам", false,
                func() { showCompareDialog() }), false, false, 0)
        selBar.PackStart(mkSelBtn("Сменить группу", "Перенести отмеченные хосты в другую группу", false,
                func() { u.changeGroupDialog() }), false, false, 0)
        selBar.PackStart(mkSelBtn("Удалить", "Удалить отмеченные хосты (с подтверждением)", true,
                func() { u.deleteSelected() }), false, false, 0)
        u.selReveal, _ = gtk.RevealerNew()
        u.selReveal.SetTransitionType(gtk.REVEALER_TRANSITION_TYPE_SLIDE_UP)
        u.selReveal.SetRevealChild(false)
        u.selReveal.Add(selBar)
        midBox.PackStart(u.selReveal, false, false, 0)

        addRow := boxNew(gtk.ORIENTATION_HORIZONTAL, 4)
        u.addEntry, _ = gtk.EntryNew()
        u.addEntry.SetWidthChars(8) // v1.13.2: компактный минимум ряда добавления
        u.addEntry.SetPlaceholderText("IP или список через запятую/пробел")
        addRow.PackStart(u.addEntry, true, true, 0)
        // v1.23.0 (замечание дизайна): «Удалить рядом с Добавить легко нажать
        // по ошибке». Порядок: поле → Добавить (главная, акцентная) → Изменить
        // → Удалить (красная контурная, прижата к правому краю).
        btnAdd := buttonNew("Добавить")
        addClass(btnAdd, "suggested")
        btnAdd.Connect("clicked", func() { u.addFromEntry() })
        u.addEntry.Connect("activate", func() { u.addFromEntry() })
        btnEdit := buttonNew("Изменить")
        btnEdit.SetTooltipText("Изменить имя, адрес и группу выбранного хоста (двойной клик теперь открывает карточку — v1.25.0)")
        btnEdit.Connect("clicked", func() {
                ips := u.selectedHosts()
                if len(ips) == 0 {
                        warnDialog(app.window, "Выберите хост в списке")
                        return
                }
                u.editHostDialog(ips[0])
        })
        btnDel := buttonNew("Удалить")
        addClass(btnDel, "destructive")
        btnDel.SetTooltipText("Удалить выбранные хосты (с подтверждением)")
        btnDel.Connect("clicked", func() { u.deleteSelected() })
        addRow.PackStart(btnAdd, false, false, 0)
        addRow.PackStart(btnEdit, false, false, 0)
        addRow.PackEnd(btnDel, false, false, 0)
        midBox.PackStart(addRow, false, false, 0)

        // ===== right: quick actions =====
        // v1.13.2: карточка «Действия» высокая (доступы + действия + импорт
        // ≈ 600 px), а видимой странице достаётся ~440 px — карточка задавала
        // странице минимальную высоту 700 px, GtkStack прокручивал страницу,
        // и низ карточки (кнопки импорта) пропадал под сгибом. Теперь
        // содержимое карточки живёт в СВОЕЙ вертикальной прокрутке
        // (минимум 120 px): страница «Хосты» стала компактной, панель
        // никогда не срезается, при тесном окне карточка прокручивается
        // внутри себя.
        rightCard, rightOuter := cardBox("Действия")
        rightBox := boxNew(gtk.ORIENTATION_VERTICAL, 6)
        rsc, _ := gtk.ScrolledWindowNew(nil, nil)
        rsc.SetPolicy(gtk.POLICY_NEVER, gtk.POLICY_AUTOMATIC)
        rsc.SetMinContentHeight(120)
        rsc.Add(rightBox)
        rightOuter.PackStart(rsc, true, true, 0)

        // v1.24.0 (пункт 1 remote.txt): логин, пароли root/ключа и SSH-ключ
        // убраны с главного экрана — они больше не «светятся» на виду.
        // Форма доступов переехала в Настройки → Администрирование
        // (settings.go, страница admin), значения те же: store.State.
        // v1.23.0: панель «Действия» сгруппирована по смыслу (замечание
        // дизайна: «кнопки разбросаны без логики») — секции «Диагностика»,
        // «Доступ и работа», «Копирование», «Опасные действия»; у каждой
        // кнопки значок («в кнопках нет иконок, приходится читать каждую
        // подпись»); «Скрипт…» больше не выглядит главной кнопкой (класс
        // suggested снят — путались состояния «выбрано» и «главное»);
        // опасные кнопки вынесены в отдельную секцию внизу.
        mkActBtn := func(kind, label, tip string, fn func()) *gtk.Button {
                b, _ := gtk.ButtonNew()
                hb := boxNew(gtk.ORIENTATION_HORIZONTAL, 6)
                img, _ := gtk.ImageNew()
                setIcon(img, kind, currentPalette().Text, 14)
                registerIcon(img, kind)
                lbl := labelNew(label)
                hb.PackStart(img, false, false, 0)
                hb.PackStart(lbl, false, false, 0)
                b.Add(hb)
                b.SetTooltipText(tip)
                addClass(b, "actbtn")
                b.Connect("clicked", func() { fn() })
                return b
        }
        actSec := func(text string) *gtk.Label {
                l := labelNew(text)
                addClass(l, "actsec")
                l.SetXAlign(0)
                return l
        }
        mkSecGrid := func() *gtk.Grid {
                g, _ := gtk.GridNew()
                g.SetRowSpacing(5)
                g.SetColumnSpacing(5)
                g.SetHAlign(gtk.ALIGN_CENTER)
                return g
        }
        put := func(g *gtk.Grid, row, col, span int, kind, label, tip string, fn func()) *gtk.Button {
                b := mkActBtn(kind, label, tip, fn)
                g.Attach(b, col, row, span, 1)
                return b
        }

        // ---- Диагностика ----
        rightBox.PackStart(actSec("ДИАГНОСТИКА"), false, false, 0)
        diagGrid := mkSecGrid()
        put(diagGrid, 0, 0, 1, "pulse", "Ping",
                "Проверить доступность порта SSH (TCP 22) на выбранных хостах",
                func() { runPingAction(u.selectedHosts()) })
        put(diagGrid, 0, 1, 1, "info", "Инфо о системе",
                "ОС, ядро, CPU, память, диск и аптайм каждого выбранного хоста",
                func() { runSysInfoAction(u.selectedHosts()) })
        put(diagGrid, 1, 0, 1, "user", "Кто входил",
                "Последние входы (last) и кто в системе сейчас (who) на выбранных хостах",
                func() { runLastAction(u.selectedHosts()) })
        put(diagGrid, 1, 1, 1, "disk", "Диски",
                "Заполненность файловых систем (df -h) на выбранных хостах",
                func() { runDiskAction(u.selectedHosts()) })
        put(diagGrid, 2, 0, 2, "updates", "Обновления",
                "Проверить доступные обновления пакетов (dnf check-update) — без установки",
                func() { runUpdatesAction(u.selectedHosts()) })
        // v1.22.0: «Проверить подключение» — проверка доступности И авторизации
        put(diagGrid, 3, 0, 2, "bolt", "Проверить подключение",
                "Проверить доступность порта SSH и авторизацию с текущими логином/паролем/ключом\nна выбранных хостах (или на всех, если ничего не отмечено)",
                func() {
                        ips := u.selectedHosts()
                        if len(ips) == 0 {
                                ips = u.targetHosts()
                        }
                        if len(ips) == 0 {
                                warnDialog(app.window, "Список хостов пуст — добавьте хотя бы один адрес")
                                return
                        }
                        logf("info", "🔎 Проверка подключения: %d хост(ов)", len(ips))
                        runPingAction(ips)
                })
        rightBox.PackStart(diagGrid, false, false, 0)

        // ---- Доступ и работа ----
        rightBox.PackStart(actSec("ДОСТУП И РАБОТА"), false, false, 0)
        accGrid := mkSecGrid()
        put(accGrid, 0, 0, 1, "term", "Терминалы",
                "Перейти к мульти-терминалам: текущее выделение хостов будет подключено",
                func() { app.activateNav("multiterm") })
        put(accGrid, 0, 1, 1, "folder", "SFTP",
                "Открыть двухпанельный файловый менеджер для обмена файлами с хостами",
                func() { app.activateNav("sftp") })
        put(accGrid, 1, 0, 2, "play", "Скрипт…",
                "Выбрать скрипт, посмотреть его и подтвердить запуск на выбранных хостах",
                func() { u.scriptRunDialog() })
        // v1.21.0: кнопка «Принтеры» — окно system-config-printer выбранного
        // хоста открывается на ЭТОМ компьютере (SSH X11-форвардинг, как
        // ssh -Y). Одно нажатие вместо: ssh -Y admin@хост → «yes» → su →
        // system-config-printer.
        put(accGrid, 2, 0, 2, "printer", "Принтеры",
                "Открыть окно настройки принтеров (system-config-printer) выбранного\n"+
                        "хоста на ЭТОМ компьютере через SSH X11-форвардинг — то же, что\n"+
                        "ssh -Y admin@хост, su и запуск вручную, но одним нажатием.\n"+
                        "Нужен один выбранный хост; при включённом root-режиме окно\n"+
                        "открывается с правами root (пароль su передаётся автоматически).",
                func() { runPrinterAction(u.selectedHosts()) })
        rightBox.PackStart(accGrid, false, false, 0)

        // ---- Копирование ----
        rightBox.PackStart(actSec("КОПИРОВАНИЕ"), false, false, 0)
        cpGrid := mkSecGrid()
        put(cpGrid, 0, 0, 1, "copy", "Копировать IP",
                "Скопировать адреса выбранных хостов в буфер обмена (для писем, документации, inventory)",
                func() {
                        ips := u.selectedHosts()
                        if len(ips) == 0 {
                                warnDialog(app.window, "Отметьте хосты в списке")
                                return
                        }
                        if cb, err := gtk.ClipboardGet(gdk.SELECTION_CLIPBOARD); err == nil && cb != nil {
                                cb.SetText(strings.Join(ips, "\n"))
                                logf("ok", "📋 Скопировано IP-адресов: %d", len(ips))
                                app.setStatus(fmt.Sprintf("Скопировано: %d IP", len(ips)))
                        }
                })
        // v1.22.0: копирование имён выбранных хостов — для писем и документации
        put(cpGrid, 0, 1, 1, "copy", "Копировать имя",
                "Скопировать имена выбранных хостов (как в списке) в буфер обмена",
                func() {
                        ips := u.selectedHosts()
                        if len(ips) == 0 {
                                warnDialog(app.window, "Отметьте хосты в списке")
                                return
                        }
                        names := make([]string, 0, len(ips))
                        for _, ip := range ips {
                                if h := store.FindHost(ip); h != nil {
                                        names = append(names, h.DisplayName())
                                } else {
                                        names = append(names, ip)
                                }
                        }
                        if cb, err := gtk.ClipboardGet(gdk.SELECTION_CLIPBOARD); err == nil && cb != nil {
                                cb.SetText(strings.Join(names, "\n"))
                                logf("ok", "📋 Скопировано имён хостов: %d", len(names))
                                app.setStatus(fmt.Sprintf("Скопировано: %d имён", len(names)))
                        }
                })
        rightBox.PackStart(cpGrid, false, false, 0)

        // ---- Опасные действия (v1.22.0 красные; v1.23.0 — отдельная секция
        // с «черепной» подписью внизу карточки, подальше от обычных кнопок,
        // и двойным подтверждением — случайный клик не проходит) ----
        rightBox.PackStart(actSec("ОПАСНЫЕ ДЕЙСТВИЯ"), false, false, 0)
        pwGrid := mkSecGrid()
        btnReboot := put(pwGrid, 0, 0, 1, "restart", "Перезагрузка",
                "Аккуратная перезагрузка выбранных хостов (shutdown -r now, с подтверждением)",
                func() { u.powerAction("reboot") })
        addClass(btnReboot, "danger")
        btnPoweroff := put(pwGrid, 0, 1, 1, "power", "Выключение",
                "Аккуратное выключение выбранных хостов (shutdown -h now, с подтверждением)",
                func() { u.powerAction("poweroff") })
        addClass(btnPoweroff, "danger")
        rightBox.PackStart(pwGrid, false, false, 0)

        // v1.15.0: история быстрых команд ВИДНА — кнопка «История» рядом с
        // полем; команды сохраняются между сеансами (state.json).
        // Раньше история была только невидимой: стрелки ↑↓ в памяти сеанса.
        cmdRow := boxNew(gtk.ORIENTATION_HORIZONTAL, 4)
        cmdE, _ := gtk.EntryNew()
        cmdE.SetWidthChars(12) // v1.13.2
        cmdE.SetPlaceholderText("Быстрая команда… (↑↓ — история)")
        histBtn := buttonNew("История")
        histBtn.SetTooltipText("Показать историю быстрых команд — щёлкните по строке, чтобы подставить её в поле")
        snipBtn := buttonNew("Сниппеты")
        snipBtn.SetTooltipText("Сохранённые команды (сниппеты): вставить в поле, добавить или удалить — v1.22.0")
        cmdRow.PackStart(cmdE, true, true, 0)
        cmdRow.PackStart(histBtn, false, false, 0)
        cmdRow.PackStart(snipBtn, false, false, 0)
        // v1.26.0 (доработка Б1.4): cmdRow уходит в общий нижний тулбар
        hist := newHistory()
        hist.load(store.State.QuickCmdHist)
        cmdE.Connect("key-press-event", func(_ *gtk.Entry, ev *gdk.Event) bool {
                ke := gdk.EventKeyNewFromEvent(ev)
                switch ke.KeyVal() {
                case gdk.KEY_Return, gdk.KEY_KP_Enter:
                        cmd := entText(cmdE)
                        if strings.TrimSpace(cmd) == "" {
                                return true
                        }
                        ips := u.selectedHosts()
                        if len(ips) == 0 {
                                warnDialog(app.window, "Отметьте хосты в списке слева — на них уйдёт команда")
                                return true
                        }
                        // массовое изменение — отдельное подтверждение
                        if !massGuard(ips, "Быстрая команда: "+cmd, 0) {
                                return true
                        }
                        hist.push(cmd)
                        store.State.QuickCmdHist = hist.items
                        _ = store.Save()
                        go runQuickCommand(ips, cmd)
                        cmdE.SetText("")
                        return true
                case gdk.KEY_Up:
                        cmdE.SetText(hist.up())
                        return true
                case gdk.KEY_Down:
                        cmdE.SetText(hist.down())
                        return true
                }
                return false
        })
        histBtn.Connect("clicked", func() {
                showQuickHistoryDialog(cmdE, hist)
        })
        snipBtn.Connect("clicked", func() {
                showQuickSnippetsDialog(cmdE)
        })

        btnImp := buttonNew("Импорт файла")
        btnImp.SetTooltipText("Импорт хостов из файла: Ansible inventory (INI/YAML) или простой список по одному в строке")
        btnImp.Connect("clicked", func() { importAnsibleDialog() })
        btnRem := buttonNew("Remmina")
        btnRem.SetTooltipText("Импорт подключений Remmina из ~/.config/remmina (имя, адрес, группа)")
        btnRem.Connect("clicked", func() { importRemminaDialog() })
        btnPaste := buttonNew("Вставить список")
        btnPaste.SetTooltipText("Добавить хосты, вставив список адресов текстом")
        btnPaste.Connect("clicked", func() { importPasteDialog() })
        btnExp := buttonNew("Экспорт")
        btnExp.SetTooltipText("Экспорт в Ansible inventory (INI/YAML)")
        btnExp.Connect("clicked", func() { exportAnsibleDialog() })
        // v1.13.1: один ряд из 4 кнопок требовал ~500 px (панель Действия
        // не влезала при узком окне) — сетка 2×2 занимает ~250 px.
        impGrid, _ := gtk.GridNew()
        impGrid.SetRowSpacing(4)
        impGrid.SetColumnSpacing(4)
        impGrid.Attach(btnImp, 0, 0, 1, 1)
        impGrid.Attach(btnRem, 1, 0, 1, 1)
        impGrid.Attach(btnPaste, 0, 1, 1, 1)
        impGrid.Attach(btnExp, 1, 1, 1, 1)
        impGrid.SetHAlign(gtk.ALIGN_FILL)
        // v1.26.0 (доработка Б1.4): «Быстрая команда», история/сниппеты и
        // импорт/экспорт собраны в единый нижний тулбар с подложкой
        raToolbar := boxNew(gtk.ORIENTATION_VERTICAL, 6)
        addClass(raToolbar, "ra-toolbar")
        raToolbar.PackStart(cmdRow, false, false, 0)
        raToolbar.PackStart(impGrid, false, false, 0)
        rightBox.PackStart(raToolbar, false, false, 0)

        // панели регулируются мышью: границы можно тянуть влево-вправо,
        // положение запоминается между сеансами
        root.PackStart(makeHPaned("hosts-groups",
                leftCard,
                makeHPaned("hosts-actions", midCard, rightCard, 560),
                240), true, true, 0)

        u.refreshAll()
        u.widget = root
        return u
}

// ---------- grid helper ----------

type simpleGrid struct {
        w *gtk.Grid
}

func mkGrid() *simpleGrid {
        g, _ := gtk.GridNew()
        g.SetRowSpacing(3)
        g.SetColumnSpacing(6)
        return &simpleGrid{w: g}
}

func (g *simpleGrid) attach(w gtk.IWidget, x, y, wd, h int) {
        g.w.Attach(w, x, y, wd, h)
}

// ---------- tree helper ----------

func makeTree(titles []string, types []glib.Type) (*gtk.TreeView, *gtk.ListStore) {
        return makeTreeM(titles, types, nil)
}

// makeTreeM — makeTree с поддержкой Pango-markup в указанных колонках
// (например, чтобы имя хоста было жирным, а IP — приглушённым).
func makeTreeM(titles []string, types []glib.Type, markupCols map[int]bool) (*gtk.TreeView, *gtk.ListStore) {
        tv, err := gtk.TreeViewNew()
        if err != nil {
                return nil, nil
        }
        store, err := gtk.ListStoreNew(types...)
        if err != nil {
                return nil, nil
        }
        tv.SetModel(store)
        tv.SetHeadersVisible(true)
        for i, t := range titles {
                col, _ := gtk.TreeViewColumnNew()
                col.SetTitle(t)
                cell, _ := gtk.CellRendererTextNew()
                col.PackStart(cell, true)
                if markupCols != nil && markupCols[i] {
                        col.AddAttribute(cell, "markup", i)
                } else {
                        col.AddAttribute(cell, "text", i)
                }
                if i == HCOL_DISP || i == GCOL_NAME {
                        col.SetExpand(true)
                }
                // NB: foreground для скрытой цветовой колонки хостов привязывается
                // ТОЛЬКО в makeHostTree; здесь нельзя — у SFTP-деревьев пустые
                // заголовки тоже на индексе 4, и GTK читал имена файлов как цвета.
                tv.AppendColumn(col)
        }
        return tv, store
}

// makeHostTree — дерево хостов.
// v1.23.0 (замечания дизайна):
//   * ПЕРВОЙ визуальной колонкой идёт чекбокс (CellRendererToggle) —
//     «для хостов нет чекбоксов», а кнопки «Выбрать все»/«Снять выделение»
//     без чекбоксов выглядели «висящими». Чекбокс — зеркало GTK-выделения:
//     клик по чекбоксу меняет выделение строки, любое выделение — чекбокс.
//   * Колонка статуса — Pango-markup с цветной точкой (раньше цвет был
//     привязан к скрытой колонке и точка всегда была серой).
//   * Колонка «Метки» убрана из списка (была почти пустой и занимала
//     место) — метки видны в подсказке строки и по-прежнему в поиске.
//   * Подсказка строки: статус + группа + среда + метки (query-tooltip).
// Визуальные позиции колонок: 0=чекбокс, 1=статус, 2=Хост, 3=IP(скр.),
// 4=Группа, 5=цвет(скр.), 6=★. Эти индексы используют клики сортировки.
func makeHostTree(onToggle func(path string)) (*gtk.TreeView, *gtk.ListStore) {
        tv, err := gtk.TreeViewNew()
        if err != nil {
                return nil, nil
        }
        // v1.26.0: +3 булевых колонки видимости hover-иконок (hosts_hover.go)
        st, err := gtk.ListStoreNew(glib.TYPE_STRING, glib.TYPE_STRING, glib.TYPE_STRING, glib.TYPE_STRING, glib.TYPE_STRING,
                glib.TYPE_STRING, glib.TYPE_STRING, glib.TYPE_BOOLEAN, glib.TYPE_STRING,
                glib.TYPE_BOOLEAN, glib.TYPE_BOOLEAN, glib.TYPE_BOOLEAN)
        if err != nil {
                return nil, nil
        }
        tv.SetModel(st)
        tv.SetHeadersVisible(true)
        // порядок и заголовки ВИДИМЫХ колонок (HCOL_TAGS(5) без колонки —
        // метки видны в подсказке строки); явный индекс колонки модели у
        // каждой видимой колонки — чтобы не сбиться после удаления «Метки»
        type hcol struct {
                store  int
                title  string
                markup bool
        }
        cols := []hcol{
                {HCOL_STATUS, "", true},  // цветная точка статуса
                {HCOL_DISP, "Хост", true},
                {HCOL_IP, "", false},
                {HCOL_GROUP, "Группа", true},
                {HCOL_COLOR, "", false},
                {HCOL_FAV, "", false},
        }
        for _, t := range cols {
                col, _ := gtk.TreeViewColumnNew()
                col.SetTitle(t.title)
                cell, _ := gtk.CellRendererTextNew()
                col.PackStart(cell, true)
                if t.markup {
                        col.AddAttribute(cell, "markup", t.store)
                } else {
                        col.AddAttribute(cell, "text", t.store)
                }
                if t.store == HCOL_DISP {
                        col.SetExpand(true)
                }
                tv.AppendColumn(col)
        }
        hideCol(tv, HCOL_IP)   // позиция 2 на момент вызова
        hideCol(tv, HCOL_COLOR) // позиция 4
        // чекбокс выбора — вставляется ПЕРВОЙ колонкой после скрытия служебных
        tog, err := gtk.CellRendererToggleNew()
        if err == nil && tog != nil {
                tog.SetActivatable(true)
                togCol, _ := gtk.TreeViewColumnNew()
                togCol.SetTitle("")
                togCol.PackStart(tog, false)
                togCol.AddAttribute(tog, "active", HCOL_SEL)
                tog.Connect("toggled", func(_ *gtk.CellRendererToggle, pathStr string) {
                        if onToggle != nil {
                                onToggle(pathStr)
                        }
                })
                tv.InsertColumn(togCol, 0)
        }
        // v1.26.0 (доработка Б2.1): колонка hover-действий — терминал/SFTP/
        // карточка под курсором строки
        setupHostsHover(tv, st)
        return tv, st
}

func hideCol(tv *gtk.TreeView, idx int) {
        n := 0
        for c := tv.GetColumns(); c != nil; c = c.Next() {
                if n == idx {
                        if col, ok := c.Data().(*gtk.TreeViewColumn); ok && col != nil {
                                col.SetVisible(false)
                        }
                        return
                }
                n++
        }
}

// ---------- data refresh ----------

func (u *HostsUI) refreshAll() {
        u.refreshGroups()
        u.refreshHostList()
}

func (u *HostsUI) refreshGroups() {
        if u.groupStore == nil {
                return
        }
        // v1.21.0 (жалоба: «при переходе по другим вкладкам выделение слетает»):
        // активная группа запоминается до очистки модели и восстанавливается
        // после перезаливки — activateNav("hosts") вызывает refreshAll при
        // каждом возврате на вкладку, и раньше выбор группы сбрасывался
        prevGroup := ""
        if g, ok := u.selectedGroup(); ok && g != "Все хосты" {
                prevGroup = g
        }
        u.groupStore.Clear()
        counts := store.GroupCounts()
        groups := store.Groups()
        // ensure default group visible
        hasDef := false
        for _, g := range groups {
                if g == "Общие" {
                        hasDef = true
                }
        }
        if !hasDef {
                groups = append([]string{"Общие"}, groups...)
        }
        sort.Strings(groups[1:])
        // v1.22.0 (дорожная карта, P1): явная строка «Все хосты» — раньше
        // «все» можно было получить только снятием выбора с группы, что не
        // было очевидно. Total = сумма всех хостов.
        total := 0
        for _, c := range counts {
                total += c
        }
        allIter := u.groupStore.Append()
        _ = u.groupStore.Set(allIter, []int{GCOL_NAME, GCOL_COUNT, GCOL_RAW},
                []interface{}{"<span foreground=\"#94a3b8\">●</span>  <b>Все хосты</b>",
                        fmt.Sprintf("%d", total), "Все хосты"})
        for _, g := range groups {
                iter := u.groupStore.Append()
                mk := fmt.Sprintf("<span foreground=\"%s\">●</span>  %s",
                        groupColor(g), xmlEscapeStr(g))
                _ = u.groupStore.Set(iter, []int{GCOL_NAME, GCOL_COUNT, GCOL_RAW},
                        []interface{}{mk, fmt.Sprintf("%d", counts[g]), g})
        }
        if prevGroup != "" {
                u.selectGroup(prevGroup) // выбирает строку заново (вызовет refreshHostList — идемпотентно)
        }
}

// updateSortTitles обновляет заголовки «Хост»/«Группа» стрелкой направления
// сортировки (v1.22.0; v1.23.0 — позиции видимых колонок 2 и 4, вперёд
// добавлены чекбокс и markup-статус).
func (u *HostsUI) updateSortTitles() {
        names := map[int]string{2: "Хост", 4: "Группа"}
        cols := map[int]int{2: 0, 4: 1}
        ci := 0
        for c := u.hostTree.GetColumns(); c != nil; c = c.Next() {
                col, ok := c.Data().(*gtk.TreeViewColumn)
                idx := ci
                ci++
                if !ok || col == nil {
                        continue
                }
                if name, known := names[idx]; known {
                        if sc, active := cols[idx]; active && u.sortCol == sc {
                                if u.sortAsc {
                                        col.SetTitle(name + " ▲")
                                } else {
                                        col.SetTitle(name + " ▼")
                                }
                        } else {
                                col.SetTitle(name)
                        }
                }
        }
}

func (u *HostsUI) refreshHostList() {
        if u.hostStore == nil {
                return
        }
        // v1.21.0 (жалоба: «при переходе по другим вкладкам выделение слетает,
        // каждый раз надо выделять/выбирать хосты»): выделение хостов
        // запоминается до очистки модели и восстанавливается после —
        // refreshAll вызывается при каждом возврате на вкладку и из
        // планировщика/мониторинга, и раньше все отметки сбрасывались.
        selIPs := u.selectedHosts()
        u.hostStore.Clear()
        selGroup, hasGroup := u.selectedGroup()
        hosts := make([]HostEntry, len(store.State.Hosts))
        copy(hosts, store.State.Hosts)
        sort.Slice(hosts, func(i, j int) bool {
                if hosts[i].Group != hosts[j].Group {
                        return hosts[i].Group < hosts[j].Group
                }
                return hosts[i].DisplayName() < hosts[j].DisplayName()
        })
        // v1.22.0 (дорожная карта, P1): сортировка кликом по заголовку колонки
        // («Хост», «Группа») — asc/desc переключается повторным кликом.
        // sortCol: -1 = естественный порядок (группа, имя), 0 = по имени,
        // 1 = по группе.
        if u.sortCol == 1 { // Группа
                sort.SliceStable(hosts, func(i, j int) bool {
                        gi, gj := hosts[i].Group, hosts[j].Group
                        ni, nj := hosts[i].DisplayName(), hosts[j].DisplayName()
                        if gi != gj {
                                if u.sortAsc {
                                        return gi < gj
                                }
                                return gi > gj
                        }
                        if u.sortAsc {
                                return ni < nj
                        }
                        return ni > nj
                })
        } else if u.sortCol == 0 { // Хост — по имени
                sort.SliceStable(hosts, func(i, j int) bool {
                        if u.sortAsc {
                                return hosts[i].DisplayName() < hosts[j].DisplayName()
                        }
                        return hosts[i].DisplayName() > hosts[j].DisplayName()
                })
        }
        for _, h := range hosts {
                if hasGroup && selGroup != "Все хосты" && h.Group != selGroup {
                        continue
                }
                if u.favOnly && !h.Fav {
                        continue
                }
                if u.filter != "" && !hostMatchesFilter(h, u.filter) {
                        continue
                }
                // v1.22.0: фильтр статуса — «не проверялся» = пустой статус
                if u.statusFilter == "none" && h.Status != "" {
                        continue
                }
                if u.statusFilter != "" && u.statusFilter != "none" && h.Status != u.statusFilter {
                        continue
                }
                emoji, color := statusView(h.Status)
                // v1.23.0: статус — ЦВЕТНАЯ точка markup'ом (раньше цвет
                // писался в скрытую колонку, и точка всегда была серой)
                statusMk := fmt.Sprintf("<span foreground=\"%s\" size=\"larger\">%s</span>", color, emoji)
                statusW := statusWord(h.Status)
                pth, _ := paletteOf(store.State.Settings.Theme)
                disp := xmlEscapeStr(h.DisplayName())
                if strings.TrimSpace(h.Name) != "" {
                        disp = "<b>" + disp + "</b>  <span size=\"smaller\" foreground=\"" + pth.Dim + "\">" + xmlEscapeStr(h.IP) + "</span>"
                }
                if h.Fav {
                        disp = "★ " + disp
                }
                // среда рядом с хостом: цветной бейдж «Тест»/«Продакшен»
                disp += envBadge(h.Env)
                tags := ""
                for i, t := range h.Tags {
                        if i > 0 {
                                tags += " "
                        }
                        tags += "#" + t
                }
                // группа подсвечивается тем же цветом, что и в списке групп слева
                groupMk := fmt.Sprintf("<span foreground=\"%s\" size=\"smaller\">● %s</span>",
                        groupColor(h.Group), xmlEscapeStr(h.Group))
                // v1.23.0: подсказка строки — статус, группа, среда, метки
                tip := fmt.Sprintf("<b>%s</b> (%s) · Статус: %s · Группа: %s",
                        xmlEscapeStr(h.DisplayName()), xmlEscapeStr(h.IP), statusW, xmlEscapeStr(h.Group))
                if h.Env != "" {
                        tip += " · Среда: " + xmlEscapeStr(h.Env)
                }
                if tags != "" {
                        tip += "\nМетки: " + xmlEscapeStr(tags)
                }
                tip += fmt.Sprintf("\n<i>Чекбокс — отметить хост, двойной клик — карточка</i>")
                iter := u.hostStore.Append()
                _ = u.hostStore.Set(iter,
                        []int{HCOL_STATUS, HCOL_DISP, HCOL_IP, HCOL_GROUP, HCOL_COLOR, HCOL_TAGS, HCOL_FAV, HCOL_SEL, HCOL_TIP},
                        []interface{}{statusMk, disp, h.IP, groupMk, color, tags, map[bool]string{true: "★", false: ""}[h.Fav], false, tip})
        }
        if len(selIPs) > 0 {
                u.selectHostsByIP(selIPs)
        }
}

// selectHostsByIP — программно выделить хосты по IP (пропускаются строки,
// скрытые фильтром/группой). Используется для сохранения выделения при
// обновлении списка (v1.21.0).
func (u *HostsUI) selectHostsByIP(ips []string) {
        if u.hostTree == nil || len(ips) == 0 {
                return
        }
        want := make(map[string]bool, len(ips))
        for _, ip := range ips {
                want[ip] = true
        }
        sel, err := u.hostTree.GetSelection()
        if err != nil {
                return
        }
        m, ok := treeModelOf(u.hostTree)
        if !ok {
                return
        }
        iter, ok2 := m.GetIterFirst()
        for ok2 {
                if want[iterGetString(m, iter, HCOL_IP)] {
                        sel.SelectIter(iter)
                }
                ok2 = m.IterNext(iter)
        }
}

// syncSelCheckboxes — v1.23.0: чекбоксы выбора — зеркало GTK-выделения.
// Вызывается из сигнала selection "changed": любая смена выделения (клик,
// Ctrl+A, Esc, программное selectHostsByIP) обновляет чекбоксы всех строк.
func (u *HostsUI) syncSelCheckboxes() {
        if u.hostTree == nil || u.hostStore == nil || u.ckSync {
                return
        }
        sel, err := u.hostTree.GetSelection()
        if err != nil {
                return
        }
        m, ok := treeModelOf(u.hostTree)
        if !ok {
                return
        }
        u.ckSync = true
        defer func() { u.ckSync = false }()
        iter, ok2 := m.GetIterFirst()
        for ok2 {
                checked := sel.IterIsSelected(iter)
                _ = u.hostStore.SetValue(iter, HCOL_SEL, checked)
                ok2 = m.IterNext(iter)
        }
        // v1.25.0: плавающая панель выделения — «Выбрано: N» и видимость
        u.updateSelBar()
}

// updateSelBar — v1.25.0: обновляет плавающую панель выделения под списком
// хостов (текст «Выбрано: N» и reveal_child = отмечено больше нуля).
func (u *HostsUI) updateSelBar() {
        if u == nil || u.selReveal == nil || u.selLbl == nil {
                return
        }
        n := len(u.selectedHosts())
        u.selLbl.SetText(fmt.Sprintf("Выбрано: %d", n))
        u.selReveal.SetRevealChild(n > 0)
}

// hostMetricPct — последние метрики хоста из кэша монитора (v1.25.0):
// SSH не вызывается — читается monUI.hist (последняя точка замера) под
// мьютексом монитора. ok=false, если мониторинг ещё не построен или по
// этому хосту данных нет. Вызывать в главном потоке (перед построением
// моделей/диалогов) — чтение под мьютексом короткое, но блокирующее.
func hostMetricPct(ip string) (cpu, ram, disk float64, ok bool) {
        if app == nil || app.monUI == nil {
                return 0, 0, 0, false
        }
        app.monUI.mu.Lock()
        defer app.monUI.mu.Unlock()
        pts := app.monUI.hist[ip]
        if len(pts) == 0 {
                return 0, 0, 0, false
        }
        last := pts[len(pts)-1]
        return last.cpu, last.ram, last.disk, true
}

// hostMatchesFilter — фильтр поиска по списку хостов (v1.25.0: умные
// токены через пробел; одиночный свободный текст работает как раньше).
// Поддерживаемые токены:
//   status:online / status:offline / status:problem — статус хоста
//     (online = «ok»/«run», offline = «fail»/«», problem = «warn»);
//   cpu:>N, cpu:<N, ram:>N, ram:<N, disk:>N, disk:<N — метрики из кэша
//     монитора; пока данных нет (hostMetricPct ok=false) токен не совпадает;
//   group:текст — подстрока в группе (без учёта регистра);
//   os:текст — подстрока в метках/имени/группе (отдельного поля ОС в
//     модели нет — ищем честно, что есть);
//   fav:yes / fav:no — избранные хосты.
// Всё остальное — свободный текст (имя/IP/группа/среда/метки, прежнее
// поведение v1.22). Все токены должны совпасть одновременно (И);
// пустой фильтр совпадает со всем.
func hostMatchesFilter(h HostEntry, filter string) bool {
        for _, tok := range strings.Fields(filter) {
                switch {
                case tok == "status:online":
                        if h.Status != "ok" && h.Status != "run" {
                                return false
                        }
                case tok == "status:offline":
                        if h.Status != "fail" && h.Status != "" {
                                return false
                        }
                case tok == "status:problem":
                        if h.Status != "warn" {
                                return false
                        }
                case strings.HasPrefix(tok, "fav:"):
                        if h.Fav != (strings.TrimPrefix(tok, "fav:") == "yes") {
                                return false
                        }
                case strings.HasPrefix(tok, "group:"):
                        if !strings.Contains(strings.ToLower(h.Group), strings.TrimPrefix(tok, "group:")) {
                                return false
                        }
                case strings.HasPrefix(tok, "os:"):
                        needle := strings.TrimPrefix(tok, "os:")
                        hay := strings.ToLower(h.Name + " " + h.Group)
                        hit := strings.Contains(hay, needle)
                        if !hit {
                                for _, t := range h.Tags {
                                        if strings.Contains(strings.ToLower(t), needle) {
                                                hit = true
                                                break
                                        }
                                }
                        }
                        if !hit {
                                return false
                        }
                case strings.HasPrefix(tok, "cpu:"), strings.HasPrefix(tok, "ram:"), strings.HasPrefix(tok, "disk:"):
                        kind := tok[:3]
                        val := tok[4:]
                        op := ">="
                        switch {
                        case strings.HasPrefix(val, ">"):
                                op, val = ">", val[1:]
                        case strings.HasPrefix(val, "<"):
                                op, val = "<", val[1:]
                        }
                        num, err := strconv.ParseFloat(val, 64)
                        if err != nil {
                                // узнаваемый префикс с нечисловым значением —
                                // хост не подходит (предсказуемо для power-user'ов)
                                return false
                        }
                        cpu, ram, disk, ok := hostMetricPct(h.IP)
                        if !ok {
                                return false // данных монитора ещё нет
                        }
                        v := cpu
                        if kind == "ram" {
                                v = ram
                        } else if kind == "disk" {
                                v = disk
                        }
                        switch op {
                        case ">":
                                if !(v > num) {
                                        return false
                                }
                        case "<":
                                if !(v < num) {
                                        return false
                                }
                        default: // >=
                                if !(v >= num) {
                                        return false
                                }
                        }
                default:
                        // свободный текст — прежнее поведение (обратная совместимость)
                        if !hostMatchesFree(h, tok) {
                                return false
                        }
                }
        }
        return true
}

// hostMatchesFree — свободный текст в hostMatchesFilter (прежнее поведение:
// имя/IP/группа/среда и метки, «prod» или «#prod»).
func hostMatchesFree(h HostEntry, filter string) bool {
        for _, s := range []string{h.IP, h.Name, h.Group, h.Env} {
                if strings.Contains(strings.ToLower(s), filter) {
                        return true
                }
        }
        // метки: «prod» или «#prod» — подстрока без решётки ищется в каждой метке
        for _, t := range h.Tags {
                if strings.Contains(strings.ToLower(t), strings.TrimPrefix(filter, "#")) {
                        return true
                }
        }
        return false
}

func xmlEscapeStr(s string) string {
        r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
        return r.Replace(s)
}

func statusView(status string) (string, string) {
        switch status {
        case "ok":
                return "●", "#34d399"
        case "fail":
                return "●", "#f87171"
        case "warn":
                return "●", "#fbbf24"
        case "run":
                return "◐", "#60a5fa"
        }
        return "○", "#667089"
}

// statusWord — слово-описание статуса для подсказок строки (v1.23.0).
func statusWord(status string) string {
        return map[string]string{
                "ok": "Онлайн", "fail": "Недоступен", "warn": "Есть замечания",
                "run": "В работе", "": "Не проверялся",
        }[status]
}

// setStatusWord заменяет «Статус: X» в сохранённой подсказке строки
// (updateStatusRow не перезаливает список — правит только подсказку).
func setStatusWord(tip, status string) string {
        idx := strings.Index(tip, "Статус: ")
        if idx < 0 {
                return tip
        }
        rest := tip[idx+len("Статус: "):]
        end := strings.Index(rest, " ·")
        if end < 0 {
                return tip
        }
        return tip[:idx] + "Статус: " + statusWord(status) + rest[end:]
}

func (u *HostsUI) selectedGroup() (string, bool) {
        if u.groupTree == nil {
                return "", false
        }
        sel, err := u.groupTree.GetSelection()
        if err != nil {
                return "", false
        }
        mI, iter, ok := sel.GetSelected()
        if !ok {
                u.lastGroup = ""
                return "Все хосты", true // default: all hosts
        }
        m, ok2 := anyTreeModel(mI)
        if !ok2 {
                return "", false
        }
        g := iterGetString(m, iter, GCOL_RAW)
        if g == "" { // совместимость со старыми сохранениями
                g = iterGetString(m, iter, GCOL_NAME)
        }
        u.lastGroup = g
        return g, true
}

// selectGroup programmatically selects a group row by name; "Все хосты"
// selects the explicit «Все хосты» row (added in v1.22.0), "" clears the
// selection which also means "all hosts".
func (u *HostsUI) selectGroup(name string) {
        if u.groupTree == nil {
                return
        }
        m, ok := treeModelOf(u.groupTree)
        if !ok {
                return
        }
        sel, err := u.groupTree.GetSelection()
        if err != nil {
                return
        }
        if name == "" {
                sel.UnselectAll()
                return
        }
        iter, ok2 := m.GetIterFirst()
        for ok2 {
                raw := iterGetString(m, iter, GCOL_RAW)
                if raw == name || iterGetString(m, iter, GCOL_NAME) == name {
                        sel.SelectIter(iter)
                        return
                }
                ok2 = m.IterNext(iter)
        }
}

func (u *HostsUI) groupAtPos(x, y int) (string, bool) {
        path, _, _, _, ok2 := u.groupTree.GetPathAtPos(x, y)
        if !ok2 || path == nil {
                return "", false
        }
        m, ok := treeModelOf(u.groupTree)
        if !ok {
                return "", false
        }
        iter, err := m.GetIter(path)
        if err != nil {
                return "", false
        }
        s := iterGetString(m, iter, GCOL_RAW)
        if s == "" {
                s = iterGetString(m, iter, GCOL_NAME) // совместимость со старыми сохранениями
        }
        if s == "" || s == "Все хосты" {
                return "", false
        }
        return s, true
}

// dbg prints debug lines to stdout when RA_DEBUG is set (autotest support).
func dbg(msg string) {
        if os.Getenv("RA_DEBUG") != "" {
                fmt.Println(msg)
        }
}

// groupFromPath resolves a group name for an already-computed tree path.
func (u *HostsUI) groupFromPath(path *gtk.TreePath) (string, bool) {
        if path == nil {
                return "", false
        }
        m, ok := treeModelOf(u.groupTree)
        if !ok {
                return "", false
        }
        iter, err := m.GetIter(path)
        if err != nil {
                return "", false
        }
        s := iterGetString(m, iter, GCOL_RAW)
        if s == "" {
                s = iterGetString(m, iter, GCOL_NAME) // совместимость со старыми сохранениями
        }
        if s == "" || s == "Все хосты" {
                return "", false
        }
        return s, true
}

// requireSelection проверяет, что хосты выделены, и подсказывает, как это сделать.
func (u *HostsUI) requireSelection() ([]string, bool) {
        ips := u.selectedHosts()
        if len(ips) == 0 {
                warnDialog(app.window, "Сначала отметьте хосты в списке (Ctrl/Shift + клик — несколько строк).\n\n"+
                        "Так безопаснее: действие не попадёт на машины, которые вы не планировали затронуть.")
                return nil, false
        }
        return ips, true
}

// scriptRunDialog — двухшаговый запуск скрипта: выбор файла → предпросмотр
// и список целей → явное подтверждение. Раньше кнопка сразу запускала
// скрипт на выделенных хостах, что было опасно и непредсказуемо.
func (u *HostsUI) scriptRunDialog() {
        ips, ok := u.requireSelection()
        if !ok {
                return
        }
        if !needCreds() {
                return
        }
        fn := fileChooser(app.window, "Выберите скрипт", gtk.FILE_CHOOSER_ACTION_OPEN, "")
        if fn == "" {
                return
        }
        preview := ""
        size := ""
        if data, err := os.ReadFile(fn); err == nil {
                size = fmt.Sprintf("%d КБ", len(data)/1024+1)
                txt := string(data)
                lines := strings.Split(txt, "\n")
                if len(lines) > 80 {
                        txt = strings.Join(lines[:80], "\n") + "\n… (показаны первые 80 строк)"
                }
                if len(txt) > 8000 {
                        txt = txt[:8000] + "\n…"
                }
                preview = txt
        } else {
                preview = "(не удалось прочитать файл)"
        }
        d, derr := gtk.DialogNewWithButtons("Запуск скрипта", app.window, gtk.DIALOG_MODAL,
                []interface{}{"▶ Запустить на хостах", gtk.RESPONSE_ACCEPT},
                []interface{}{"Отмена", gtk.RESPONSE_CANCEL},
        )
        if derr != nil || d == nil {
                return
        }
        defer d.Destroy()
        registerModal(d)
        d.SetDefaultSize(640, 560)
        box, _ := d.GetContentArea()
        box.SetMarginStart(12)
        box.SetMarginEnd(12)
        box.SetMarginTop(10)
        box.SetMarginBottom(6)

        head := labelNew("")
        head.SetMarkup(fmt.Sprintf("Выбранный скрипт: <b>%s</b>  <span foreground=\"#8b93a5\">(%s)</span>\n"+
                "<span foreground=\"#8b93a5\">Полный путь:</span> <tt>%s</tt>\n"+
                "<span foreground=\"#8b93a5\">Будет выполнен на %d хост(ах):</span> <b>%s</b>",
                xmlEscapeStr(filepath.Base(fn)), size, xmlEscapeStr(fn), len(ips), xmlEscapeStr(strings.Join(ips, ", "))))
        head.SetXAlign(0)
        head.SetLineWrap(true)
        box.PackStart(head, false, false, 4)

        pv := labelNew("Содержимое скрипта:")
        addClass(pv, "ratitle")
        pv.SetXAlign(0)
        box.PackStart(pv, false, false, 2)

        tv, _ := gtk.TextViewNew()
        tv.SetEditable(false)
        tv.SetMonospace(true)
        tvSet(tv, 120)
        tvSetText(tv, preview)
        psc := scrolled(tv, 0)
        psc.SetVExpand(true)
        box.PackStart(psc, true, true, 4)

        warn := labelNew("Скрипт загружается во временный файл на каждом хосте и выполняется через sh." +
                map[bool]string{true: " Включено повышение до root (su).", false: ""}[store.State.UseRoot])
        addClass(warn, "ramuted")
        warn.SetXAlign(0)
        warn.SetLineWrap(true)
        box.PackStart(warn, false, false, 4)
        box.ShowAll()

        if d.Run() == gtk.RESPONSE_ACCEPT {
                if !massGuard(ips, "Скрипт "+filepath.Base(fn), map[bool]int{true: 1, false: 0}[store.State.UseRoot]) {
                        return
                }
                logf("info", "📜 Скрипт %s на %d хост(ов) — подтверждено", filepath.Base(fn), len(ips))
                go runQuickScript(ips, fn)
        }
}

// restoreSession восстанавливает выбранную группу и выделение хостов.
func (u *HostsUI) restoreSession(s SessionState) {
        if s.Group != "" && s.Group != "Все хосты" {
                u.selectGroup(s.Group)
        }
        if len(s.SelectedHosts) == 0 || u.hostTree == nil {
                return
        }
        sel, err := u.hostTree.GetSelection()
        if err != nil {
                return
        }
        m, ok := treeModelOf(u.hostTree)
        if !ok {
                return
        }
        want := map[string]bool{}
        for _, ip := range s.SelectedHosts {
                want[ip] = true
        }
        iter, ok2 := m.GetIterFirst()
        for ok2 {
                if want[iterGetString(m, iter, HCOL_IP)] {
                        sel.SelectIter(iter)
                }
                ok2 = m.IterNext(iter)
        }
}

// applyHostMove performs the actual "drag host(s) onto a group" operation.
// It runs on the GTK main loop via glibIdle, after the DnD signal machinery
// has fully finished, and never crashes on the drop row.
func (u *HostsUI) applyHostMove(txt string, dropPath *gtk.TreePath, x, y int) {
        if os.Getenv("RA_DEBUG") != "" {
                fmt.Printf("[dnd] drop at (%d,%d) path=%v\n", x, y, dropPath)
        }
        group, ok := u.groupFromPath(dropPath)
        if !ok {
                group, ok = u.groupAtPos(x, y)
        }
        dbg(fmt.Sprintf("[dnd] target group -> %q ok=%v", group, ok))
        if !ok {
                logf("warn", "↷ Перетащите хост на строку группы слева (например «Общие»)")
                if os.Getenv("RA_DEBUG") != "" {
                        fmt.Println("[dnd] no group row at drop point")
                }
                return
        }
        n := 0
        for _, ip := range strings.Split(txt, "\n") {
                ip = strings.TrimSpace(ip)
                if ip == "" {
                        continue
                }
                if h := store.FindHost(ip); h != nil {
                        h.Group = group
                        n++
                }
        }
        if n == 0 {
                return
        }
        // make sure the target group is registered (host groups show up
        // automatically; this covers groups created while dragging)
        _ = store.AddGroup(group)
        _ = store.Save()
        u.refreshAll()
        logf("ok", "↷ %d хост(ов) → группа «%s»", n, group)
}

func (u *HostsUI) selectedHosts() []string {
        return selectedStrings(u.hostTree, HCOL_IP)
}

func (u *HostsUI) targetHosts() []string {
        sel := u.selectedHosts()
        if len(sel) > 0 {
                return sel
        }
        var out []string
        m, ok := treeModelOf(u.hostTree)
        if !ok {
                return nil
        }
        iter, ok2 := m.GetIterFirst()
        for ok2 {
                out = append(out, iterGetString(m, iter, HCOL_IP))
                ok2 = m.IterNext(iter)
        }
        return out
}

func (u *HostsUI) addFromEntry() {
        raw := entText(u.addEntry)
        group, _ := u.selectedGroup()
        if group == "Все хосты" || group == "" {
                group = "Общие"
        }
        added := 0
        var errs []string
        for _, tok := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == ';' || r == '\n' }) {
                tok = strings.TrimSpace(tok)
                if tok == "" {
                        continue
                }
                if err := store.AddHost(tok, group); err != nil {
                        errs = append(errs, tok)
                } else {
                        added++
                }
        }
        u.addEntry.SetText("")
        _ = store.Save()
        u.refreshAll()
        if added > 0 {
                logf("ok", "➕ Добавлено хостов: %d (группа «%s»)", added, group)
        }
        if len(errs) > 0 {
                logf("warn", "⚠ Пропущены (дубли/пустые): %s", strings.Join(errs, ", "))
        }
}

func (u *HostsUI) deleteSelected() {
        ips := u.selectedHosts()
        if len(ips) == 0 {
                return
        }
        if !confirmDialog(app.window, fmt.Sprintf("Удалить выбранные хосты (%d)?", len(ips))) {
                return
        }
        store.RemoveHosts(ips)
        _ = store.Save()
        u.refreshAll()
        logf("ok", "🗑 Удалено хостов: %d", len(ips))
}

// hostColDefs — переключаемые колонки таблицы хостов для меню «Колонки»
// (v1.25.0). Ключи сохраняются в Settings.HostCols (список ВИДИМЫХ
// колонок); заголовки — подписи пунктов меню.
var hostColDefs = []struct {
        key, title string
}{
        {"status", "Статус"},
        {"host", "Хост"},
        {"group", "Группа"},
        {"fav", "★ Избранное"},
}

// applyHostCols — v1.25.0: применяет сохранённую видимость колонок.
// Пустой Settings.HostCols = все колонки видны (поведение по умолчанию
// и обратная совместимость со старыми сохранениями).
func (u *HostsUI) applyHostCols() {
        if u.hostTree == nil || len(u.colRefs) == 0 {
                return
        }
        visible := store.State.Settings.HostCols
        if len(visible) == 0 {
                for _, def := range hostColDefs {
                        if col := u.colRefs[def.key]; col != nil {
                                col.SetVisible(true)
                        }
                }
                return
        }
        set := make(map[string]bool, len(visible))
        for _, k := range visible {
                set[k] = true
        }
        for _, def := range hostColDefs {
                if col := u.colRefs[def.key]; col != nil {
                        col.SetVisible(set[def.key])
                }
        }
}

// saveHostCols — v1.25.0: сохраняет текущую видимость колонок в настройки.
func (u *HostsUI) saveHostCols() {
        var vis []string
        for _, def := range hostColDefs {
                if col := u.colRefs[def.key]; col != nil && col.GetVisible() {
                        vis = append(vis, def.key)
                }
        }
        store.State.Settings.HostCols = vis
        _ = store.Save()
}

// buildColsMenu — v1.25.0: заполняет gtk.Menu пунктов gtk.CheckMenuItem
// по колонкам таблицы (кнопка «Колонки» в тулбаре списка хостов).
func (u *HostsUI) buildColsMenu(mb *gtk.MenuButton) {
        if mb == nil || len(u.colRefs) == 0 {
                return
        }
        menu, err := gtk.MenuNew()
        if err != nil || menu == nil {
                return
        }
        for _, def := range hostColDefs {
                key := def.key
                mi, e := gtk.CheckMenuItemNewWithLabel(def.title)
                if e != nil || mi == nil {
                        continue
                }
                if col := u.colRefs[key]; col != nil && col.GetVisible() {
                        mi.SetActive(true)
                }
                mi.Connect("toggled", func() {
                        col := u.colRefs[key]
                        if col == nil {
                                return
                        }
                        col.SetVisible(mi.GetActive())
                        u.saveHostCols()
                        logf("info", "🗂 Колонка «%s»: %s",
                                def.title, map[bool]string{true: "показана", false: "скрыта"}[mi.GetActive()])
                })
                menu.Append(mi)
        }
        menu.ShowAll()
        mb.SetPopup(menu)
}

// changeGroupDialog — v1.25.0: быстрый перенос отмеченных хостов в другую
// группу (кнопка «Сменить группу» плавающей панели выделения).
func (u *HostsUI) changeGroupDialog() {
        ips := u.selectedHosts()
        if len(ips) == 0 {
                warnDialog(app.window, "Сначала отметьте хосты в списке")
                return
        }
        groups := store.Groups()
        if len(groups) == 0 {
                warnDialog(app.window, "Нет ни одной группы — создайте её на панели «Группы»")
                return
        }
        d, err := gtk.DialogNewWithButtons("Сменить группу", app.window, gtk.DIALOG_MODAL,
                []interface{}{"Перенести", gtk.RESPONSE_ACCEPT},
                []interface{}{"Отмена", gtk.RESPONSE_CANCEL},
        )
        if err != nil || d == nil {
                return
        }
        defer d.Destroy()
        registerModal(d)
        d.SetDefaultSize(380, 150)
        box, _ := d.GetContentArea()
        box.SetMarginStart(12)
        box.SetMarginEnd(12)
        box.SetMarginTop(10)
        box.SetMarginBottom(6)
        head := labelNew(fmt.Sprintf("Перенести %d хост(ов) в группу:", len(ips)))
        head.SetXAlign(0)
        box.PackStart(head, false, false, 4)
        grpC, _ := gtk.ComboBoxTextNew()
        for _, g := range groups {
                grpC.AppendText(g)
        }
        grpC.SetActive(0)
        box.PackStart(grpC, false, false, 4)
        box.ShowAll()
        if d.Run() == gtk.RESPONSE_ACCEPT {
                g := ""
                if grpC.GetActive() >= 0 {
                        g = grpC.GetActiveText()
                }
                if g == "" {
                        return
                }
                n := 0
                for _, ip := range ips {
                        if h := store.FindHost(ip); h != nil {
                                // адрес и имя сохраняются, меняется только группа
                                if err := store.UpdateHost(h.IP, h.IP, h.Name, g); err == nil {
                                        n++
                                }
                        }
                }
                if n > 0 {
                        _ = store.AddGroup(g)
                        _ = store.Save()
                        u.refreshAll()
                        logf("ok", "↷ %d хост(ов) → группа «%s»", n, g)
                }
        }
}

// ApplyStatusFilter — v1.25.0 (контракт для страницы «Обзор», dashboard.go):
// программно выставить фильтр статуса списка хостов.
// kind: "all" | "online" | "offline" | "problem".
// Метод ничего не паникует, если UI ещё не построен: при отсутствии combo
// фильтр выставляется напрямую, при построенном — через SetActive (его
// обработчик сам выставит фильтр и перезальёт список).
func (u *HostsUI) ApplyStatusFilter(kind string) {
        if u == nil {
                return
        }
        var idx int
        var filt string
        switch kind {
        case "online":
                idx, filt = 1, "ok"
        case "offline":
                idx, filt = 2, "fail"
        case "problem":
                idx, filt = 5, "warn" // пункт «● Проблемные», v1.25.0
        default: // all
                idx, filt = 0, ""
        }
        if u.statusCombo != nil {
                // SetActive вызывает «changed» только при смене пункта, поэтому
                // фильтр и перезаливка делаются явно — двойной refresh
                // идемпотентен (выделение восстанавливается).
                u.statusCombo.SetActive(idx)
        }
        u.statusFilter = filt
        u.refreshHostList()
}

// updateStatusRow updates a host row badge after background work.
func (u *HostsUI) updateStatusRow(ip, status string) {
        store.SetHostStatus(ip, status)
        glibIdle(func() {
                m, ok := treeModelOf(u.hostTree)
                if !ok {
                        return
                }
                iter, ok2 := m.GetIterFirst()
                for ok2 {
                        if iterGetString(m, iter, HCOL_IP) == ip {
                                emoji, color := statusView(status)
                                // v1.23.0: цветная точка markup'ом + обновление подсказки
                                mk := fmt.Sprintf("<span foreground=\"%s\" size=\"larger\">%s</span>", color, emoji)
                                _ = u.hostStore.SetValue(iter, HCOL_STATUS, mk)
                                _ = u.hostStore.SetValue(iter, HCOL_COLOR, color)
                                if tip := iterGetString(m, iter, HCOL_TIP); tip != "" {
                                        _ = u.hostStore.SetValue(iter, HCOL_TIP, setStatusWord(tip, status))
                                }
                                return
                        }
                        ok2 = m.IterNext(iter)
                }
        })
        // v1.25.0: счётчик «колокольчика» в шапке пересчитывается после
        // смены статуса (nil-safe — updateBell сам уходит в glibIdle)
        if app != nil {
                app.updateBell()
        }
}

func (u *HostsUI) resetAllStatus() {
        for i := range store.State.Hosts {
                store.State.Hosts[i].Status = ""
        }
        glibIdle(func() {
                m, ok := treeModelOf(u.hostTree)
                if !ok {
                        return
                }
                iter, ok2 := m.GetIterFirst()
                for ok2 {
                        _ = u.hostStore.SetValue(iter, HCOL_STATUS, "<span foreground=\"#667089\" size=\"larger\">○</span>")
                        _ = u.hostStore.SetValue(iter, HCOL_COLOR, "#667089")
                        if tip := iterGetString(m, iter, HCOL_TIP); tip != "" {
                                _ = u.hostStore.SetValue(iter, HCOL_TIP, setStatusWord(tip, ""))
                        }
                        ok2 = m.IterNext(iter)
                }
        })
}

// renameSelectedGroup asks a new name and renames the group everywhere.
func (u *HostsUI) renameSelectedGroup() {
        g, ok := u.selectedGroup()
        if !ok {
                warnDialog(app.window, "Выберите группу в списке слева")
                return
        }
        if g == "Все хосты" {
                warnDialog(app.window, "«Все хосты» — это не группа, а сводный список")
                return
        }
        newName, ok := entryDialog(app.window, "Переименовать группу", "Новое имя группы", g)
        if !ok {
                return
        }
        newName = strings.TrimSpace(newName)
        if newName == "" || newName == g {
                return
        }
        if err := store.RenameGroup(g, newName); err != nil {
                warnDialog(app.window, err.Error())
                return
        }
        _ = store.Save()
        u.refreshAll()
        u.selectGroup(newName)
        logf("ok", "✎ Группа «%s» переименована в «%s»", g, newName)
}

// editHostDialog changes name/address/group of one host (double-click or ✎).
func (u *HostsUI) editHostDialog(ip string) {
        h := store.FindHost(ip)
        if h == nil {
                warnDialog(app.window, "Хост не найден: "+ip)
                return
        }
        d, err := gtk.DialogNewWithButtons("Хост: "+h.DisplayName(), app.window, gtk.DIALOG_MODAL,
                []interface{}{"Сохранить", gtk.RESPONSE_ACCEPT},
                []interface{}{"Отмена", gtk.RESPONSE_CANCEL},
        )
        if err != nil || d == nil {
                return
        }
        defer d.Destroy()
        d.SetDefaultSize(430, 210)
        box, _ := d.GetContentArea()
        box.SetMarginStart(12)
        box.SetMarginEnd(12)
        box.SetMarginTop(8)
        box.SetMarginBottom(4)

        nameE, _ := gtk.EntryNew()
        nameE.SetPlaceholderText("например: web-1, банк-ecad")
        nameE.SetText(h.Name)
        ipE, _ := gtk.EntryNew()
        ipE.SetPlaceholderText("192.168.1.10 или host:2222")
        ipE.SetText(h.IP)
        grpC, _ := gtk.ComboBoxTextNew()
        groups := store.Groups()
        active := 0
        for i, g := range groups {
                grpC.AppendText(g)
                if g == h.Group {
                        active = i
                }
        }
        if len(groups) > 0 {
                grpC.SetActive(active)
        }

        g1 := mkGrid()
        g1.attach(labelNew("Имя:"), 0, 0, 1, 1)
        g1.attach(nameE, 1, 0, 1, 1)
        g1.attach(labelNew("Адрес:"), 0, 1, 1, 1)
        g1.attach(ipE, 1, 1, 1, 1)
        g1.attach(labelNew("Группа:"), 0, 2, 1, 1)
        g1.attach(grpC, 1, 2, 1, 1)
        tagE, _ := gtk.EntryNew()
        tagE.SetPlaceholderText("prod, web — метки через запятую (для поиска и фильтров)")
        tagE.SetText(strings.Join(h.Tags, ", "))
        g1.attach(labelNew("Метки:"), 0, 3, 1, 1)
        g1.attach(tagE, 1, 3, 1, 1)
        // среда: показывается цветным бейджем рядом с хостом и учитывается
        // при подтверждении массовых изменений
        envC, _ := gtk.ComboBoxTextNew()
        envC.AppendText("Не задана")
        for _, e := range hostEnvs[1:] {
                envC.AppendText(e)
        }
        envActive := 0
        for i, e := range hostEnvs {
                if e != "" && e == h.Env {
                        envActive = i
                }
        }
        envC.SetActive(envActive)
        g1.attach(labelNew("Среда:"), 0, 4, 1, 1)
        g1.attach(envC, 1, 4, 1, 1)
        favC, _ := gtk.CheckButtonNewWithLabel("★ Избранный хост (показывается со звёздочкой)")
        favC.SetActive(h.Fav)
        g1.attach(favC, 1, 5, 1, 1)
        box.PackStart(g1.w, false, false, 4)
        hint := labelNew("Имя — как хост показывается во всех списках и отчётах.\nАдрес — IP или хост:порт; метки — для поиска;\nсреда («Тест»/«Продакшен») — цветной бейдж и допподтверждение массовых изменений.")
        addClass(hint, "ramuted")
        hint.SetXAlign(0)
        box.PackStart(hint, false, false, 2)
        box.ShowAll()

        if d.Run() == gtk.RESPONSE_ACCEPT {
                newIP := strings.TrimSpace(entText(ipE))
                newName := strings.TrimSpace(entText(nameE))
                newGrp := ""
                if grpC.GetActive() >= 0 {
                        newGrp = grpC.GetActiveText()
                }
                if err := store.UpdateHost(ip, newIP, newName, newGrp); err != nil {
                        warnDialog(app.window, err.Error())
                        return
                }
                if newGrp != "" {
                        _ = store.AddGroup(newGrp)
                }
                // метки: разбор «prod, web» → []string
                var tags []string
                for _, t := range strings.Split(entText(tagE), ",") {
                        t = strings.TrimSpace(t)
                        t = strings.TrimPrefix(t, "#")
                        if t != "" {
                                tags = append(tags, t)
                        }
                }
                store.SetTags(ip, tags)
                // среда: «Не задана» = пустая строка
                newEnv := ""
                if envC.GetActive() > 0 {
                        newEnv = envC.GetActiveText()
                }
                if env := store.FindHost(ip); env != nil {
                        env.Env = newEnv
                }
                if favC.GetActive() != h.Fav {
                        store.ToggleFav(ip)
                }
                _ = store.Save()
                u.refreshAll()
                if app.sftpUI != nil {
                        app.sftpUI.refreshHosts()
                }
                if app.monUI != nil {
                        app.monUI.refreshHostCombo()
                }
                logf("ok", "✎ Хост обновлён: %s (%s, группа «%s»)", map[bool]string{true: newName, false: newIP}[newName != ""], newIP, newGrp)
        }
}

// ---------- command history ----------

type history struct {
        items []string
        pos   int
        draft string
}

func newHistory() *history { return &history{} }

// selString — значение первой выделенной строки в колонке col (v1.15.0,
// для диалога истории быстрых команд).
func selString(tv *gtk.TreeView, col int) string {
        s := selectedStrings(tv, col)
        if len(s) == 0 {
                return ""
        }
        return s[0]
}

// load восстанавливает сохранённую историю быстрых команд (v1.15.0).
func (h *history) load(items []string) {
        for _, s := range items {
                if strings.TrimSpace(s) != "" {
                        h.items = append(h.items, s)
                }
        }
        if len(h.items) > 100 {
                h.items = h.items[len(h.items)-100:]
        }
        h.pos = len(h.items)
}

// showQuickHistoryDialog — видимая история быстрых команд (v1.15.0):
// щелчок по строке подставляет команду в поле; двойной — сразу выполняет.
func showQuickHistoryDialog(cmdE *gtk.Entry, h *history) {
        d, err := gtk.DialogNewWithButtons("История быстрых команд", app.window, gtk.DIALOG_MODAL,
                []interface{}{"Закрыть", gtk.RESPONSE_CLOSE},
        )
        if err != nil || d == nil {
                return
        }
        defer d.Destroy()
        registerModal(d)
        d.SetDefaultSize(620, 420)
        box, _ := d.GetContentArea()
        box.SetMarginStart(10)
        box.SetMarginEnd(10)
        box.SetMarginTop(8)
        if len(h.items) == 0 {
                lb := labelNew("История пуста — выполните первую команду через поле «Быстрая команда».")
                lb.SetLineWrap(true)
                box.PackStart(lb, false, false, 12)
        } else {
                tv, st := makeTree([]string{"Команда"}, []glib.Type{glib.TYPE_STRING})
                for i := len(h.items) - 1; i >= 0; i-- { // свежие сверху
                        iter := st.Append()
                        _ = st.Set(iter, []int{0}, []interface{}{h.items[i]})
                }
                sel, _ := tv.GetSelection()
                sel.SetMode(gtk.SELECTION_SINGLE)
                sc := scrolled(tv, 0)
                sc.SetVExpand(true)
                box.PackStart(sc, true, true, 4)
                hint := labelNew("Щелчок — подставить в поле · двойной щелчок — подставить и закрыть диалог")
                addClass(hint, "ramuted")
                hint.SetXAlign(0)
                box.PackStart(hint, false, false, 4)
                tv.Connect("button-press-event", func(_ *gtk.TreeView, ev *gdk.Event) bool {
                        eb := gdk.EventButtonNewFromEvent(ev)
                        if eb.Button() == 1 && eb.Type() == gdk.EVENT_2BUTTON_PRESS {
                                cmdE.SetText(selString(tv, 0))
                                d.Response(gtk.RESPONSE_CLOSE)
                                return true
                        }
                        if eb.Button() == 1 && eb.Type() == gdk.EVENT_BUTTON_PRESS {
                                cmdE.SetText(selString(tv, 0))
                        }
                        return false
                })
        }
        box.ShowAll()
        d.Run()
}

// showQuickSnippetsDialog — сохранённые команды (сниппеты) для поля
// «Быстрая команда» (v1.22.0, дорожная карта P1): вставка в поле одним
// щелчком, добавление нового сниппета и удаление выбранного. Сниппеты
// хранятся в state.json и переживают перезапуск.
func showQuickSnippetsDialog(cmdE *gtk.Entry) {
        d, err := gtk.DialogNewWithButtons("Сниппеты команд", app.window, gtk.DIALOG_MODAL,
                []interface{}{"Закрыть", gtk.RESPONSE_CLOSE},
        )
        if err != nil || d == nil {
                return
        }
        defer d.Destroy()
        registerModal(d)
        d.SetDefaultSize(620, 460)
        box, _ := d.GetContentArea()
        box.SetMarginStart(10)
        box.SetMarginEnd(10)
        box.SetMarginTop(8)
        box.SetMarginBottom(6)

        newE, _ := gtk.EntryNew()
        newE.SetPlaceholderText("Новая команда (например: df -h / ; systemctl restart nginx)")
        btnAdd := buttonNew("Добавить")
        addRow := boxNew(gtk.ORIENTATION_HORIZONTAL, 4)
        addRow.PackStart(newE, true, true, 0)
        addRow.PackStart(btnAdd, false, false, 0)
        box.PackStart(addRow, false, false, 4)

        tv, st := makeTree([]string{"Сниппет"}, []glib.Type{glib.TYPE_STRING})
        refill := func() {
                st.Clear()
                for i, s := range store.State.QuickSnippets {
                        iter := st.Append()
                        _ = st.Set(iter, []int{0}, []interface{}{fmt.Sprintf("%d. %s", i+1, s)})
                }
        }
        refill()
        sel, _ := tv.GetSelection()
        sel.SetMode(gtk.SELECTION_SINGLE)
        sc := scrolled(tv, 0)
        sc.SetVExpand(true)
        box.PackStart(sc, true, true, 4)

        btnDel := buttonNew("Удалить выбранный")
        btnDel.SetTooltipText("Удалить выбранный сниппет из списка")
        btnIns := buttonNew("Вставить в поле")
        btnIns.SetTooltipText("Подставить выбранный сниппет в поле быстрой команды")
        btnRow := boxNew(gtk.ORIENTATION_HORIZONTAL, 4)
        btnRow.PackStart(btnIns, false, false, 0)
        btnRow.PackStart(btnDel, false, false, 0)
        box.PackStart(btnRow, false, false, 4)
        hint := labelNew("Двойной щелчок по строке — подставить сниппет в поле быстрой команды.\n" +
                "Сниппеты хранятся в настройках и доступны после перезапуска.")
        addClass(hint, "ramuted")
        hint.SetXAlign(0)
        hint.SetLineWrap(true)
        box.PackStart(hint, false, false, 4)

        // числовой префикс «N. » отбрасывается при чтении строки
        pickSelected := func() string {
                s := selString(tv, 0)
                if i := strings.Index(s, ". "); i >= 0 {
                        return s[i+2:]
                }
                return s
        }
        addSnippet := func() {
                cmd := strings.TrimSpace(entText(newE))
                if cmd == "" {
                        return
                }
                for _, ex := range store.State.QuickSnippets {
                        if ex == cmd {
                                logf("warn", "⚠ Такой сниппет уже есть")
                                return
                        }
                }
                store.State.QuickSnippets = append(store.State.QuickSnippets, cmd)
                _ = store.Save()
                newE.SetText("")
                refill()
                logf("ok", "💾 Сниппет добавлен (всего: %d)", len(store.State.QuickSnippets))
        }
        btnAdd.Connect("clicked", addSnippet)
        newE.Connect("activate", addSnippet)
        btnDel.Connect("clicked", func() {
                cmd := pickSelected()
                if cmd == "" {
                        return
                }
                for i, ex := range store.State.QuickSnippets {
                        if ex == cmd {
                                store.State.QuickSnippets = append(store.State.QuickSnippets[:i], store.State.QuickSnippets[i+1:]...)
                                _ = store.Save()
                                refill()
                                logf("ok", "🗑 Сниппет удалён")
                                return
                        }
                }
        })
        insertSnippet := func() {
                if cmd := pickSelected(); cmd != "" {
                        cmdE.SetText(cmd)
                }
        }
        btnIns.Connect("clicked", insertSnippet)
        tv.Connect("button-press-event", func(_ *gtk.TreeView, ev *gdk.Event) bool {
                eb := gdk.EventButtonNewFromEvent(ev)
                if eb.Button() == 1 && eb.Type() == gdk.EVENT_2BUTTON_PRESS {
                        insertSnippet()
                        d.Response(gtk.RESPONSE_CLOSE)
                        return true
                }
                return false
        })
        box.ShowAll()
        d.Run()
}

// powerAction — перезагрузка/выключение выбранных хостов (v1.15.0,
// новые кнопки панели «Действия»). Всегда с явным подтверждением;
// команда выполняется с повышением до root (su), если настроено.
func (u *HostsUI) powerAction(mode string) {
        ips := u.selectedHosts()
        if len(ips) == 0 {
                warnDialog(app.window, "Отметьте хосты в списке слева")
                return
        }
        if !needCreds() {
                return
        }
        var cmd, taskName, verb string
        switch mode {
        case "reboot":
                cmd, taskName, verb = "shutdown -r now", "Перезагрузка", "ПЕРЕЗАГРУЗИТЬ"
        case "poweroff":
                cmd, taskName, verb = "shutdown -h now", "Выключение", "ВЫКЛЮЧИТЬ"
        default:
                return
        }
        text := fmt.Sprintf("%s %d хост(ов)?\n\n%s\n\nСоединения будут потеряны до включения машин.", verb, len(ips), strings.Join(ips, ", "))
        // v1.23.0 (замечание дизайна «опасные действия не защищены от
        // случайного нажатия»): отдельный диалог с красной кнопкой действия,
        // Enter по умолчанию = «Отмена»; после него — массовый guard.
        if !confirmDangerAction(app.window, taskName, text, verb) {
                return
        }
        if !massGuard(ips, verb+" ("+cmd+")", 1) {
                return
        }
        logf("warn", "⏻ %s: %d хост(ов): %s", taskName, len(ips), cmd)
        go runParallel(ips, taskName, func(ip string) (string, error) {
                return execOnHost(ip, cmd, true)
        })
}

func (h *history) push(s string) {
        if s == "" {
                return
        }
        if len(h.items) == 0 || h.items[len(h.items)-1] != s {
                h.items = append(h.items, s)
                if len(h.items) > 100 {
                        h.items = h.items[1:]
                }
        }
        h.pos = len(h.items)
}

func (h *history) up() string {
        if len(h.items) == 0 {
                return ""
        }
        if h.pos == len(h.items) {
                h.draft = "" // caller sets from entry before first up()
        }
        if h.pos > 0 {
                h.pos--
        }
        return h.items[h.pos]
}

func (h *history) down() string {
        if h.pos < len(h.items) {
                h.pos++
        }
        if h.pos >= len(h.items) {
                return h.draft
        }
        return h.items[h.pos]
}
