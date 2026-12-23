package main

import (
        "fmt"
        "os"
        "os/user"
        "path/filepath"
        "strings"

        "github.com/gotk3/gotk3/cairo"
        "github.com/gotk3/gotk3/gdk"
        "github.com/gotk3/gotk3/glib"
        "github.com/gotk3/gotk3/gtk"
)

type application struct {
        window      *gtk.Window
        log         *LogArea
        execUI      *ExecPanel
        statusLabel *gtk.Label
        statusDot   *gtk.Label
        dotClass    string
        progress    *gtk.ProgressBar
        headerSub   *gtk.Label
        imgTheme    *gtk.Image
        pages       *gtk.Stack
        execSplit   *gtk.Paned   // вертикальный разделитель «страницы ↔ нижняя панель»
        execBottom  *gtk.ScrolledWindow // v1.22.0: нижняя панель «Выполнение/Вывод/События» (для сворачивания)
        panelBtn    *gtk.Button // v1.22.0: кнопка «Панель» в шапке (показать/скрыть)
        navBtns     map[string]*gtk.Button
        navIcons    map[string]*gtk.Image
        active      string
        maximized   bool
        hostsUI     *HostsUI
        pbUI        *PlaybookUI
        tplUI       *TemplatesUI
        chainUI     *ChainsUI
        schedUI     *SchedUI
        monUI       *MonitorUI
        sftpUI      *SFTPUI
        mtUI        *MultiTermUI
        repUI       *ReportsUI
        auditUI     *AuditUI
        pluginsUI   *PluginsUI
        panelsUI    *PanelsUI
        dashUI      *DashUI     // v1.25.0: страница «Обзор» (dashboard.go)
        tasksUI     *TasksUI    // v1.25.0: «Центр задач» (tasks_ui.go)
        cardUI      *HostCardUI // v1.25.0: карточка компьютера (host_card.go)
        sidebarBox  *gtk.Box              // сайдбар — ширина при сворачивании
        navLbls     map[string]*gtk.Label // подписи пунктов сайдбара (скрываются при сворачивании)
        navSecs     []*gtk.Label          // заголовки секций сайдбара
        bellLbl     *gtk.Label            // счётчик уведомлений в шапке
        searchBtn   *gtk.Button           // строка глобального поиска (Ctrl+K)
}

// setExecPanelVisible — сворачивание/разворачивание нижней панели
// «Выполнение / Вывод / События» (v1.22.0, дорожная карта P1). Панель
// занимала ~20% высоты на всех вкладках даже без активных запусков.
func (a *application) setExecPanelVisible(v bool) {
        if a.execBottom == nil {
                return
        }
        a.execBottom.SetVisible(v)
        if a.panelBtn != nil {
                if v {
                        a.panelBtn.SetLabel("▼ Панель")
                        a.panelBtn.SetTooltipText("Скрыть нижнюю панель «Выполнение/Вывод/События»")
                } else {
                        a.panelBtn.SetLabel("▲ Панель")
                        a.panelBtn.SetTooltipText("Показать нижнюю панель «Выполнение/Вывод/События»")
                }
        }
}

// execPanelVisible — текущее состояние панели.
func (a *application) execPanelVisible() bool {
        if a.execBottom == nil {
                return true
        }
        return a.execBottom.GetVisible()
}

var app *application

// ---------- helpers ----------

func boxNew(orient gtk.Orientation, spacing int) *gtk.Box {
        b, _ := gtk.BoxNew(orient, spacing)
        return b
}

func labelNew(text string) *gtk.Label {
        l, _ := gtk.LabelNew(text)
        return l
}

func buttonNew(label string) *gtk.Button {
        b, _ := gtk.ButtonNewWithLabel(label)
        return b
}

func addClass(w gtk.IWidget, cls string) {
        if sc, err := w.ToWidget().GetStyleContext(); err == nil {
                sc.AddClass(cls)
        }
}

func removeClass(w gtk.IWidget, cls string) {
        if sc, err := w.ToWidget().GetStyleContext(); err == nil {
                sc.RemoveClass(cls)
        }
}

func cardBox(title string) (*gtk.Frame, *gtk.Box) {
        f, _ := gtk.FrameNew("")
        f.SetLabel("")
        addClass(f, "racard")
        b := boxNew(gtk.ORIENTATION_VERTICAL, 6)
        if title != "" {
                t := labelNew(title)
                addClass(t, "ratitle")
                t.SetXAlign(0)
                b.PackStart(t, false, false, 0)
                // v1.23.0 (замечание дизайна): «три колонки разделены слабо,
                // нужны явные заголовки панелей» — под заголовком каждой
                // карточки идёт тонкий разделитель во всю ширину
                sep, _ := gtk.SeparatorNew(gtk.ORIENTATION_HORIZONTAL)
                b.PackStart(sep, false, false, 0)
        }
        f.Add(b)
        return f, b
}

// drawRoundedRect paints a filled rounded rectangle.
func drawRoundedRect(ctx *cairo.Context, x, y, w, h, r float64, color string) {
        ctx.SetSourceRGBA(hexToRGBA(color))
        ctx.MoveTo(x+r, y)
        ctx.Arc(x+w-r, y+r, r, -0.5*pi, 0)
        ctx.Arc(x+w-r, y+h-r, r, 0, 0.5*pi)
        ctx.Arc(x+r, y+h-r, r, 0.5*pi, pi)
        ctx.Arc(x+r, y+r, r, pi, 1.5*pi)
        ctx.ClosePath()
        ctx.Fill()
}

const pi = 3.141592653589793

func hexToRGBA(hex string) (float64, float64, float64, float64) {
        var r, g, b int
        a := 1.0
        if len(hex) > 7 && hex[:4] == "rgba" {
                var rr, gg, bb int
                var aa float64
                if _, err := fmt.Sscanf(hex, "rgba(%d,%d,%d,%f)", &rr, &gg, &bb, &aa); err == nil {
                        return float64(rr) / 255.0, float64(gg) / 255.0, float64(bb) / 255.0, aa
                }
        }
        n, _ := fmt.Sscanf(hex, "#%02x%02x%02x", &r, &g, &b)
        if n != 3 {
                return 0.14, 0.15, 0.18, a
        }
        return float64(r) / 255.0, float64(g) / 255.0, float64(b) / 255.0, a
}

// ---------- frameless window behavior ----------

type edgeZone int

const (
        edgeNone edgeZone = iota
        edgeTop
        edgeBottom
        edgeLeft
        edgeRight
        edgeTL
        edgeTR
        edgeBL
        edgeBR
)

func detectEdge(w *gtk.Window, x, y int) edgeZone {
        width, height := w.GetAllocatedWidth(), w.GetAllocatedHeight()
        const m = 8
        var top, bottom, left, right bool
        if y <= m {
                top = true
        }
        if y >= height-m {
                bottom = true
        }
        if x <= m {
                left = true
        }
        if x >= width-m {
                right = true
        }
        switch {
        case top && left:
                return edgeTL
        case top && right:
                return edgeTR
        case bottom && left:
                return edgeBL
        case bottom && right:
                return edgeBR
        case top:
                return edgeTop
        case bottom:
                return edgeBottom
        case left:
                return edgeLeft
        case right:
                return edgeRight
        }
        return edgeNone
}

func gdkEdge(z edgeZone) gdk.WindowEdge {
        switch z {
        case edgeTop:
                return gdk.WINDOW_EDGE_NORTH
        case edgeBottom:
                return gdk.WINDOW_EDGE_SOUTH
        case edgeLeft:
                return gdk.WINDOW_EDGE_WEST
        case edgeRight:
                return gdk.WINDOW_EDGE_EAST
        case edgeTL:
                return gdk.WINDOW_EDGE_NORTH_WEST
        case edgeTR:
                return gdk.WINDOW_EDGE_NORTH_EAST
        case edgeBL:
                return gdk.WINDOW_EDGE_SOUTH_WEST
        case edgeBR:
                return gdk.WINDOW_EDGE_SOUTH_EAST
        }
        return gdk.WINDOW_EDGE_NORTH
}

func setupFramelessBehavior(w *gtk.Window) {
        w.Connect("button-press-event", func(_ *gtk.Window, ev *gdk.Event) bool {
                be := gdk.EventButtonNewFromEvent(ev)
                if be.Button() != gdk.BUTTON_PRIMARY {
                        return false
                }
                x, y := int(be.X()), int(be.Y())
                z := detectEdge(w, x, y)
                if z != edgeNone {
                        w.BeginResizeDrag(gdkEdge(z), gdk.BUTTON_PRIMARY, int(be.XRoot()), int(be.YRoot()), be.Time())
                        return true
                }
                return false
        })
}

// windowDragBox wraps a windowless container into an EventBox and turns it
// into a move-drag zone. Plain GtkBox/GtkLabel never receive button events
// in GTK3 (they have no GdkWindow), so the whole header previously ignored
// press-and-drag. Interactive children listed in skip are excluded by
// geometry so buttons remain clickable.
//
// NB: before starting a MOVE we check whether the press is within 8 px of
// a window EDGE (translated to window coordinates) — the header (top edge)
// and the status bar (bottom edge) cover the whole window border, and
// without this the window could not be resized vertically at all.
func windowDragBox(content gtk.IWidget, skip []gtk.IWidget) *gtk.EventBox {
        eb, err := gtk.EventBoxNew()
        if err != nil {
                return nil
        }
        eb.Add(content)
        eb.Connect("button-press-event", func(_ *gtk.EventBox, ev *gdk.Event) bool {
                be := gdk.EventButtonNewFromEvent(ev)
                if be.Button() != gdk.BUTTON_PRIMARY {
                        return false
                }
                px, py := int(be.X()), int(be.Y())
                for _, s := range skip {
                        if s == nil {
                                continue
                        }
                        al := s.ToWidget().GetAllocation()
                        ax, ay, aw, ah := al.GetRectangleInt()
                        if px >= ax && px <= ax+aw && py >= ay && py <= ay+ah {
                                return false // click belongs to an interactive child
                        }
                }
                // edge detection: translate the press point to window coordinates
                if app != nil && app.window != nil {
                        if wx, wy, terr := eb.ToWidget().TranslateCoordinates(app.window, px, py); terr == nil {
                                z := detectEdge(app.window, wx, wy)
                                if z != edgeNone {
                                        app.window.BeginResizeDrag(gdkEdge(z), gdk.BUTTON_PRIMARY, int(be.XRoot()), int(be.YRoot()), be.Time())
                                        return true
                                }
                        }
                }
                if be.Type() == gdk.EVENT_2BUTTON_PRESS {
                        app.toggleMax()
                        return true
                }
                app.window.BeginMoveDrag(gdk.BUTTON_PRIMARY, int(be.XRoot()), int(be.YRoot()), be.Time())
                return true
        })
        return eb
}

// ---------- контур изменения размера (edge strips) ----------
//
// Окно без рамки (SetDecorated(false)): системного контура, за который
// можно тянуть мышью, не существует. Раньше тянуть за края удавалось
// только в зонах шапки и статус-бара — боковые края перекрывались
// содержимым вкладок, и окно нельзя было ни сжать, ни растянуть.
// Теперь по периметру лежат тонкие (5 px) невидимые EventBox-полосы:
// они перехватывают нажатия даже над деревьями и списками, запускают
// стандартный BeginResizeDrag и показывают курсор-стрелку при наведении.

const edgePx = 5 // толщина полосы, за которую тянем

func setResizeCursor(w *gtk.EventBox, name string) {
        gw, err := w.GetWindow()
        if err != nil || gw == nil {
                return // окно ещё не реализовано — курсор не критичен
        }
        disp, derr := gdk.DisplayGetDefault()
        if derr != nil {
                return
        }
        if cur, cerr := gdk.CursorNewFromName(disp, name); cerr == nil && cur != nil {
                gw.SetCursor(cur)
        }
}

// edgeStrip создаёт невидимую полосу: side — top|bottom|left|right.
// Угловые зоны (20 px) дают диагональное растягивание.
func edgeStrip(side string) *gtk.EventBox {
        eb, err := gtk.EventBoxNew()
        if err != nil {
                return nil
        }
        addClass(eb, "raedge")
        eb.AddEvents(int(gdk.POINTER_MOTION_MASK))
        switch side {
        case "top", "bottom":
                eb.SetSizeRequest(-1, edgePx)
        default:
                eb.SetSizeRequest(edgePx, -1)
        }
        const corner = 20
        zoneOf := func(x, y int) gdk.WindowEdge {
                w, h := eb.GetAllocatedWidth(), eb.GetAllocatedHeight()
                switch side {
                case "top":
                        if x <= corner {
                                return gdk.WINDOW_EDGE_NORTH_WEST
                        }
                        if x >= w-corner {
                                return gdk.WINDOW_EDGE_NORTH_EAST
                        }
                        return gdk.WINDOW_EDGE_NORTH
                case "bottom":
                        if x <= corner {
                                return gdk.WINDOW_EDGE_SOUTH_WEST
                        }
                        if x >= w-corner {
                                return gdk.WINDOW_EDGE_SOUTH_EAST
                        }
                        return gdk.WINDOW_EDGE_SOUTH
                case "left":
                        if y <= corner {
                                return gdk.WINDOW_EDGE_NORTH_WEST
                        }
                        if y >= h-corner {
                                return gdk.WINDOW_EDGE_SOUTH_WEST
                        }
                        return gdk.WINDOW_EDGE_WEST
                default: // right
                        if y <= corner {
                                return gdk.WINDOW_EDGE_NORTH_EAST
                        }
                        if y >= h-corner {
                                return gdk.WINDOW_EDGE_SOUTH_EAST
                        }
                        return gdk.WINDOW_EDGE_EAST
                }
        }
        cursorOf := func(e gdk.WindowEdge) string {
                switch e {
                case gdk.WINDOW_EDGE_NORTH:
                        return "n-resize"
                case gdk.WINDOW_EDGE_SOUTH:
                        return "s-resize"
                case gdk.WINDOW_EDGE_WEST:
                        return "w-resize"
                case gdk.WINDOW_EDGE_EAST:
                        return "e-resize"
                case gdk.WINDOW_EDGE_NORTH_WEST:
                        return "nw-resize"
                case gdk.WINDOW_EDGE_NORTH_EAST:
                        return "ne-resize"
                case gdk.WINDOW_EDGE_SOUTH_WEST:
                        return "sw-resize"
                default:
                        return "se-resize"
                }
        }
        eb.Connect("button-press-event", func(_ *gtk.EventBox, ev *gdk.Event) bool {
                be := gdk.EventButtonNewFromEvent(ev)
                if be.Button() != gdk.BUTTON_PRIMARY {
                        return false
                }
                e := zoneOf(int(be.X()), int(be.Y()))
                if app != nil && app.window != nil {
                        app.window.BeginResizeDrag(e, gdk.BUTTON_PRIMARY, int(be.XRoot()), int(be.YRoot()), be.Time())
                }
                return true
        })
        eb.Connect("motion-notify-event", func(_ *gtk.EventBox, ev *gdk.Event) bool {
                me := gdk.EventMotionNewFromEvent(ev)
                mx, my := me.MotionVal()
                setResizeCursor(eb, cursorOf(zoneOf(int(mx), int(my))))
                return false
        })
        return eb
}

// ---------- раздвижные панели (GtkPaned) ----------
//
// Границы «группы | хосты | действия», панелей плейбука и SFTP можно
// таскать мышью влево-вправо; положения запоминаются между сеансами.

var panedRegistry []panedRef

type panedRef struct {
        name  string
        p     *gtk.Paned
        def   int
        horiz bool // ориентация: true — горизонтальный (разделитель вертикален)
}

// makeHPaned — горизонтальный разделитель с сохранением положения.
func makeHPaned(name string, left, right gtk.IWidget, defPos int) *gtk.Paned {
        return makePaned(gtk.ORIENTATION_HORIZONTAL, name, left, right, defPos)
}

// makeVPaned — вертикальный разделитель (высота панелей регулируется
// мышью и запоминается между сеансами).
func makeVPaned(name string, top, bottom gtk.IWidget, defPos int) *gtk.Paned {
        return makePaned(gtk.ORIENTATION_VERTICAL, name, top, bottom, defPos)
}

func makePaned(orient gtk.Orientation, name string, c1, c2 gtk.IWidget, defPos int) *gtk.Paned {
        p, err := gtk.PanedNew(orient)
        if err != nil {
                return nil
        }
        addClass(p, "rapaned")
        // v1.13.0/v1.13.2: предсказуемые разделители.
        //  • ОБЕ стороны защищены (shrink=false): минимальные размеры детей
        //    уважаются GTK, граница упирается в минимум, контент НИКОГДА
        //    не срезается краем окна (жалобы v1.13.0: «Действия обрезана»,
        //    «список хостов сжат») — при тесном окне появляется
        //    горизонтальная прокрутка страницы вместо обрезки;
        //  • вертикальные: вкладка сверху ≥160 px, нижняя панель
        //    «Выполнение/Вывод/События» ≥100 px — её нельзя сдавить в ноль.
        if orient == gtk.ORIENTATION_HORIZONTAL {
                p.Pack1(c1, false, false)
                p.Pack2(c2, true, false)
        } else {
                p.Pack1(c1, true, false)
                p.Pack2(c2, false, false)
        }
        panedRegistry = append(panedRegistry, panedRef{name: name, p: p, def: defPos, horiz: orient == gtk.ORIENTATION_HORIZONTAL})
        return p
}

// restorePanedPositions применяется после ShowAll: до первого выделения
// GTK ограничивает позицию выделением детей.
func restorePanedPositions() {
        apply := func() {
                for _, r := range panedRegistry {
                        pos := store.State.Session.panedPos(r.name)
                        if pos <= 0 {
                                pos = r.def
                                // Нижняя панель «Выполнение/Вывод/События»: v1.22.0 отдавал
                                // ей ~260 px даже без активных запусков. v1.23.0
                                // (замечание дизайна «нижняя панель занимает много места и
                                // почти пуста»): по умолчанию ~200 px; свернуть можно
                                // кнопкой «▼ Панель» в шапке.
                                if r.name == "execbar" && app != nil && app.window != nil {
                                        _, wh := app.window.GetSize()
                                        if wh >= 700 {
                                                pos = wh - 200
                                        } else {
                                                pos = wh * 3 / 4
                                        }
                                }
                        }
                        // v1.13.2: кламп к текущей аллокации и минимумам детей.
                        // Дефолтные (и сохранённые от БОЛЕЕ ШИРОКОГО окна) позиции
                        // больше не срезают правую/нижнюю панель: GTK3 сам НЕ урезает
                        // SetPosition — позиция «граница 560» при ширине 970 оставляла
                        // карточке «Действия» 160 px вместо 294 и СРЕЗАЛА её.
                        alloc := r.p.ToWidget().GetAllocatedWidth()
                        if !r.horiz {
                                alloc = r.p.ToWidget().GetAllocatedHeight()
                        }
                        if alloc > 10 {
                                c1, e1 := r.p.GetChild1()
                                c2, e2 := r.p.GetChild2()
                                if e1 == nil && e2 == nil && c1 != nil && c2 != nil {
                                        lo, _ := c1.ToWidget().GetPreferredWidth()
                                        hi, _ := c2.ToWidget().GetPreferredWidth()
                                        if !r.horiz {
                                                lo, _ = c1.ToWidget().GetPreferredHeight()
                                                hi, _ = c2.ToWidget().GetPreferredHeight()
                                        }
                                        maxPos := alloc - hi - 9 // 9 — ширина ручки
                                        if maxPos < lo {
                                                maxPos = lo
                                        }
                                        if pos > maxPos {
                                                pos = maxPos
                                        }
                                        if pos < lo {
                                                pos = lo
                                        }
                                        if os.Getenv("RA_DEBUG_UI") == "1" {
                                                fmt.Printf("PANEDCLAMP %s alloc=%d lo=%d hi=%d -> %d\n", r.name, alloc, lo, hi, pos)
                                        }
                                }
                        }
                        if pos > 0 {
                                r.p.SetPosition(pos)
                        }
                }
        }
        // NB: сразу после ShowAll аллокации ещё не устоялись, и GTK подрезает
        // позиции до минимумов детей; повтор через 120 мс фиксирует их точно.
        apply()
        glibTimeout(120, func() bool {
                apply()
                return false
        })
}

// savePanedPositions запоминает текущие положения разделителей в сессию.
func savePanedPositions() {
        pm := map[string]int{}
        for _, r := range panedRegistry {
                pm[r.name] = r.p.GetPosition()
        }
        store.State.Session.Paned = pm
}

func (a *application) toggleMax() {
        a.maximized = !a.maximized
        if a.maximized {
                a.window.Maximize()
        } else {
                a.window.Unmaximize()
        }
}

// ---------- header bar ----------

func buildHeader() gtk.IWidget {
        h := boxNew(gtk.ORIENTATION_HORIZONTAL, 8)
        addClass(h, "raheader")

        // traffic lights
        var interactive []gtk.IWidget
        mkTL := func(cls, tip string, fn func()) *gtk.Button {
                b, _ := gtk.ButtonNew()
                addClass(b, "tlbtn")
                addClass(b, cls)
                b.SetSizeRequest(14, 14)
                b.SetTooltipText(tip)
                b.Connect("clicked", fn)
                interactive = append(interactive, b)
                return b
        }
        h.PackStart(mkTL("tl-red", "Закрыть", func() { appQuit() }), false, false, 0)
        h.PackStart(mkTL("tl-yel", "Свернуть", func() { app.window.Iconify() }), false, false, 0)
        h.PackStart(mkTL("tl-grn", "Развернуть", func() { app.toggleMax() }), false, false, 0)

        // v1.12.0: фирменный логотип (градиентный квадрат с монитором и
        // узлами кластера) вместо текстового чипа «RA»
        var logo gtk.IWidget
        if pb := logoPixbuf(28); pb != nil {
                img, _ := gtk.ImageNewFromPixbuf(pb)
                img.SetTooltipText("RemoteAdmin")
                logo = img
        } else {
                lb := labelNew("RA")
                addClass(lb, "logochip")
                logo = lb
        }
        title := labelNew(AppName)
        addClass(title, "title")
        ver := labelNew("v" + AppVersion)
        addClass(ver, "verchip")
        app.headerSub = labelNew("")
        addClass(app.headerSub, "subtitle")

        left := boxNew(gtk.ORIENTATION_HORIZONTAL, 8)
        left.PackStart(logo, false, false, 0)
        left.PackStart(title, false, false, 0)
        left.PackStart(ver, false, false, 0)
        left.PackStart(app.headerSub, false, false, 0)
        h.PackStart(left, false, false, 2)

        // v1.25.0 (Этап 2 ТЗ «Новый дизайн»): строка глобального поиска по
        // центру шапки — открывает палитру команд Ctrl+K (palette.go),
        // как в макете Enterprise Desktop.
        p := currentPalette()
        app.searchBtn, _ = gtk.ButtonNew()
        addClass(app.searchBtn, "ra-search")
        srow := boxNew(gtk.ORIENTATION_HORIZONTAL, 8)
        simg, _ := gtk.ImageNew()
        setIcon(simg, "search", p.Dim, 15)
        srow.PackStart(simg, false, false, 0)
        srow.PackStart(labelNew("Глобальный поиск..."), false, false, 0)
        skbd := labelNew("Ctrl K")
        addClass(skbd, "ra-kbd")
        srow.PackEnd(skbd, false, false, 0)
        app.searchBtn.Add(srow)
        app.searchBtn.SetTooltipText("Глобальный поиск по разделам, хостам и шаблонам (Ctrl+K)")
        app.searchBtn.Connect("clicked", func() { openCommandPalette() })
        interactive = append(interactive, app.searchBtn)
        h.PackStart(app.searchBtn, true, true, 8)

        // v1.25.0 (Этап 2 ТЗ «Новый дизайн»): кнопка сворачивания сайдбара ☰
        btnMenu, _ := gtk.ButtonNew()
        addClass(btnMenu, "flat")
        imgMenu, _ := gtk.ImageNew()
        setIcon(imgMenu, "menu", p.Dim, 18)
        btnMenu.SetImage(imgMenu)
        btnMenu.SetTooltipText("Свернуть/развернуть меню")
        btnMenu.Connect("clicked", func() { app.toggleSidebar() })
        interactive = append(interactive, btnMenu)
        h.PackStart(btnMenu, false, false, 0)

        // right: theme switch (настройки — в боковой панели, «шестерёнку» убрали
        // по просьбе пользователя: она занимала место и дублировала сайдбар)
        app.imgTheme, _ = gtk.ImageNew()
        setIcon(app.imgTheme, "moon", p.Dim, 18)
        btnTheme, _ := gtk.ButtonNew()
        addClass(btnTheme, "flat")
        btnTheme.SetImage(app.imgTheme)
        btnTheme.SetTooltipText("Переключить тему (тёмная/светлая)")
        btnTheme.Connect("clicked", func() {
                if store.State.Settings.Theme == "dark" {
                        store.State.Settings.Theme = "light"
                } else {
                        store.State.Settings.Theme = "dark"
                }
                _ = store.Save()
                applyTheme(app.window)
                app.window.QueueDraw()
                logf("info", "🎨 Тема: %s", store.State.Settings.Theme)
        })

        interactive = append(interactive, btnTheme)

        // v1.25.0: колокольчик уведомлений — число проблемных хостов
        // (статусы fail/warn) рядом со значком; клик открывает Журнал.
        imgBell, _ := gtk.ImageNew()
        setIcon(imgBell, "bell", p.Dim, 17)
        app.bellLbl = labelNew("")
        app.bellLbl.SetVisible(false)
        addClass(app.bellLbl, "bellcount")
        btnBell, _ := gtk.ButtonNew()
        addClass(btnBell, "flat")
        brow := boxNew(gtk.ORIENTATION_HORIZONTAL, 4)
        brow.PackStart(imgBell, false, false, 0)
        brow.PackStart(app.bellLbl, false, false, 0)
        btnBell.Add(brow)
        btnBell.SetTooltipText("Проблемные хосты (открыть Журнал)")
        btnBell.Connect("clicked", func() { app.activateNav("reports") })
        interactive = append(interactive, btnBell)

        // v1.25.0: бейдж пользователя (инициалы учётной записи) — как
        // аватар в правом углу шапки в макете.
        av := labelNew(currentUserInitials())
        addClass(av, "avatarchip")
        av.SetTooltipText("Администратор: " + currentUserName())

        // v1.22.0 (дорожная карта, P1): кнопка «Панель» в шапке — свернуть
        // нижнюю панель «Выполнение/Вывод/События», когда она не нужна:
        // страницы становятся выше, а панель возвращается одним нажатием.
        app.panelBtn = buttonNew("▼ Панель")
        addClass(app.panelBtn, "flat")
        app.panelBtn.SetTooltipText("Скрыть нижнюю панель «Выполнение/Вывод/События»")
        app.panelBtn.Connect("clicked", func() {
                app.setExecPanelVisible(!app.execPanelVisible())
        })
        interactive = append(interactive, app.panelBtn)

        right := boxNew(gtk.ORIENTATION_HORIZONTAL, 2)
        right.PackStart(app.panelBtn, false, false, 0)
        right.PackStart(btnBell, false, false, 0)
        right.PackStart(av, false, false, 0)
        right.PackStart(btnTheme, false, false, 0)
        h.PackEnd(right, false, false, 0)

        // NB: the header GtkBox has no GdkWindow, so without an EventBox
        // press-and-drag never reaches us and the window cannot be moved.
        eb := windowDragBox(h, interactive)
        addClass(eb, "radrag")
        return eb
}

// ---------- sidebar navigation ----------

type navItem struct {
        id    string
        label string
        icon  string
}

// navSection — группа разделов сайдбара (v1.25.0, Этап 2 ТЗ «Новый
// дизайн»): четыре секции, как в макете Enterprise Desktop.
type navSection struct {
        title string
        items []navItem
}

var navSections = []navSection{
        {"ИНФРАСТРУКТУРА", []navItem{
                {"dash", "Обзор", "dash"},
                {"hosts", "Хосты", "server"},
                {"monitor", "Мониторинг", "pulse"},
        }},
        {"ПОДКЛЮЧЕНИЯ", []navItem{
                {"panels", "Веб-панели", "globe"},
                {"multiterm", "Терминалы", "term"},
                {"sftp", "Файлы", "folder"},
        }},
        {"АВТОМАТИЗАЦИЯ", []navItem{
                {"playbook", "Плейбуки", "play"},
                {"templates", "Библиотека", "copy"},
                {"chains", "Сценарии", "chain"},
                {"sched", "Планировщик", "clock"},
                {"plugins", "Плагины", "plugin"},
        }},
        {"АКТИВНОСТЬ", []navItem{
                {"tasks", "Центр задач", "bolt"},
                {"reports", "Журнал", "doc"},
                {"audit", "Аудит", "shield"},
        }},
}

// navItems — плоский список всех разделов (совместимость: Ctrl+1..9,
// скриншоты --shot, палитра команд, восстановление сессии).
var navItems = func() []navItem {
        var all []navItem
        for _, sec := range navSections {
                all = append(all, sec.items...)
        }
        return all
}()

// v1.19.0: цветные плитки разделов (navColors/navColorOf) удалены —
// иконки сайдбара монохромные, цвет несёт только активный пункт.

func navIconKind(id string) string {
        for _, it := range navItems {
                if it.id == id {
                        return it.icon
                }
        }
        return "server"
}

func buildSidebar() gtk.IWidget {
        sb := boxNew(gtk.ORIENTATION_VERTICAL, 0)
        addClass(sb, "raside")
        // v1.25.0 (Этап 2 ТЗ «Новый дизайн»): сайдбар 230px со сворачиванием
        // до 64px (только иконки, как в макете Enterprise Desktop); состояние
        // хранится в Settings.SidebarCollapsed.
        app.navBtns = map[string]*gtk.Button{}
        app.navIcons = map[string]*gtk.Image{}
        app.navLbls = map[string]*gtk.Label{}
        app.navSecs = nil
        app.sidebarBox = sb
        collapsed := store.State.Settings.SidebarCollapsed
        if collapsed {
                sb.SetSizeRequest(64, -1)
        } else {
                sb.SetSizeRequest(230, -1)
        }

        p := currentPalette()

        for _, sec := range navSections {
                seclbl := labelNew(sec.title)
                addClass(seclbl, "navsec")
                seclbl.SetXAlign(0)
                seclbl.SetVisible(!collapsed)
                sb.PackStart(seclbl, false, false, 0)
                app.navSecs = append(app.navSecs, seclbl)

                for _, it := range sec.items {
                        it := it
                        btn, _ := gtk.ButtonNew()
                        row := boxNew(gtk.ORIENTATION_HORIZONTAL, 8)
                        // v1.19.0: монохромный глиф без подложки; цвет значка задаёт
                        // refreshNavIcons (тёмно-серый, у активного раздела — акцентный)
                        img, _ := gtk.ImageNew()
                        row.PackStart(img, false, false, 0)
                        lbl := labelNew(it.label)
                        row.PackStart(lbl, false, false, 0)
                        lbl.SetVisible(!collapsed)
                        btn.Add(row)
                        addClass(btn, "navbtn")
                        btn.SetTooltipText(it.label)
                        btn.Connect("clicked", func() { app.activateNav(it.id) })
                        app.navBtns[it.id] = btn
                        app.navIcons[it.id] = img
                        app.navLbls[it.id] = lbl
                        sb.PackStart(btn, false, false, 0)
                }
        }

        // stretch filler
        fill, _ := gtk.BoxNew(gtk.ORIENTATION_VERTICAL, 0)
        sb.PackStart(fill, true, true, 0)

        sep, _ := gtk.SeparatorNew(gtk.ORIENTATION_HORIZONTAL)
        sb.PackStart(sep, false, false, 4)

        sec2 := labelNew("СИСТЕМА")
        addClass(sec2, "navsec")
        sec2.SetXAlign(0)
        sec2.SetVisible(!collapsed)
        sb.PackStart(sec2, false, false, 0)
        app.navSecs = append(app.navSecs, sec2)

        imgS, _ := gtk.ImageNew()
        // v1.15.0: настройки — классическая шестерёнка вместо ползунков
        setIcon(imgS, "gear", p.Dim, 18)
        btnS, _ := gtk.ButtonNew()
        rowS := boxNew(gtk.ORIENTATION_HORIZONTAL, 8)
        lblS := labelNew("Настройки")
        lblS.SetVisible(!collapsed)
        rowS.PackStart(imgS, false, false, 0)
        rowS.PackStart(lblS, false, false, 0)
        btnS.Add(rowS)
        addClass(btnS, "navbtn")
        btnS.SetTooltipText("Настройки")
        btnS.Connect("clicked", func() { showSettingsDialog() })
        app.navLbls["settings"] = lblS
        sb.PackStart(btnS, false, false, 0)

        imgA, _ := gtk.ImageNew()
        setIcon(imgA, "info", p.Dim, 18)
        btnA, _ := gtk.ButtonNew()
        rowA := boxNew(gtk.ORIENTATION_HORIZONTAL, 8)
        lblA := labelNew("О программе")
        lblA.SetVisible(!collapsed)
        rowA.PackStart(imgA, false, false, 0)
        rowA.PackStart(lblA, false, false, 0)
        btnA.Add(rowA)
        addClass(btnA, "navbtn")
        btnA.SetTooltipText("О программе RemoteAdmin")
        btnA.Connect("clicked", func() { showAboutDialog() })
        app.navLbls["about"] = lblA
        sb.PackStart(btnA, false, false, 0)

        vlbl := labelNew("v" + AppVersion + " · РЕД ОС")
        addClass(vlbl, "navsec")
        vlbl.SetXAlign(0)
        vlbl.SetMarginTop(6)
        vlbl.SetVisible(!collapsed)
        sb.PackStart(vlbl, false, false, 0)
        app.navSecs = append(app.navSecs, vlbl)

        return sb
}

// toggleSidebar — сворачивание сайдбара до 64px (только иконки) и
// обратно до 230px (v1.25.0, Этап 2 ТЗ «Новый дизайн»; кнопка ☰ в
// шапке). Состояние сохраняется в state.json.
func (a *application) toggleSidebar() {
        collapsed := !store.State.Settings.SidebarCollapsed
        store.State.Settings.SidebarCollapsed = collapsed
        _ = store.Save()
        for _, lbl := range a.navLbls {
                lbl.SetVisible(!collapsed)
        }
        for _, seclbl := range a.navSecs {
                seclbl.SetVisible(!collapsed)
        }
        if a.sidebarBox != nil {
                if collapsed {
                        a.sidebarBox.SetSizeRequest(64, -1)
                } else {
                        a.sidebarBox.SetSizeRequest(230, -1)
                }
        }
}

// updateBell — пересчёт счётчика «колокольчика» в шапке: число хостов
// со статусами fail/warn (v1.25.0). Данные берутся из state.json — без
// обращений по SSH, поэтому вызов безопасен из любой горутины.
func (a *application) updateBell() {
        glibIdle(func() {
                if a == nil || a.bellLbl == nil || store == nil {
                        return
                }
                n := 0
                for _, h := range store.State.Hosts {
                        if h.Status == "fail" || h.Status == "warn" {
                                n++
                        }
                }
                if n > 0 {
                        a.bellLbl.SetText(fmt.Sprintf("%d", n))
                        a.bellLbl.SetVisible(true)
                } else {
                        a.bellLbl.SetVisible(false)
                }
        })
}

// currentUserName — имя учётной записи администратора (бейдж-аватар).
func currentUserName() string {
        if u, err := user.Current(); err == nil && u.Username != "" {
                return u.Username
        }
        return "admin"
}

// currentUserInitials — инициалы для бейджа-аватара (до двух букв).
func currentUserInitials() string {
        name := currentUserName()
        sep := func(r rune) bool { return r == '.' || r == '_' || r == '-' || r == ' ' }
        parts := strings.FieldsFunc(name, sep)
        if len(parts) >= 2 {
                p1 := []rune(parts[0])
                p2 := []rune(parts[1])
                return strings.ToUpper(string(p1[0]) + string(p2[0]))
        }
        rs := []rune(name)
        if len(rs) >= 2 {
                return strings.ToUpper(string(rs[0]) + string(rs[1]))
        }
        return strings.ToUpper(name)
}

func (a *application) activateNav(id string) {
        if a.pages == nil {
                return
        }
        a.active = id
        a.pages.SetVisibleChildName(id)
        for _, it := range navItems {
                btn := a.navBtns[it.id]
                if btn == nil {
                        continue
                }
                if it.id == id {
                        addClass(btn, "navbtn-active")
                } else {
                        removeClass(btn, "navbtn-active")
                }
        }
        a.refreshNavIcons()
        if a.headerSub != nil {
                for _, it := range navItems {
                        if it.id == id {
                                a.headerSub.SetText("— " + it.label)
                        }
                }
        }
        // v1.22.0 (дорожная карта, P1): нижняя панель «Выполнение/Вывод/
        // События» скрыта на разделах, где она дублирует основное окно
        // (Журнал — там своя история, Аудит, Мониторинг), и показана там,
        // где запускаются задачи. На Журнале она освобождала ~20% высоты.
        switch id {
        case "reports", "audit", "monitor", "plugins", "sched", "panels",
                "dash", "tasks", "hostcard":
                a.setExecPanelVisible(false)
        case "multiterm":
                a.setExecPanelVisible(false) // терминалы занимают всю высоту
        default:
                a.setExecPanelVisible(true)
        }
        // v1.25.0: пересчёт счётчика уведомлений при каждой смене вкладки
        a.updateBell()
        if id == "sftp" && a.sftpUI != nil {
                a.sftpUI.refreshHosts()
        }
        // keep data-driven pages fresh on every visit
        switch id {
        case "reports":
                if a.repUI != nil {
                        a.repUI.refresh()
                }
        case "templates":
                if a.tplUI != nil {
                        a.tplUI.refresh()
                }
        case "chains":
                if a.chainUI != nil {
                        a.chainUI.refresh()
                }
        case "sched":
                if a.schedUI != nil {
                        a.schedUI.refresh()
                }
        case "hosts":
                if a.hostsUI != nil {
                        a.hostsUI.refreshAll()
                }
        case "playbook":
                if a.pbUI != nil {
                        a.pbUI.refreshTargetLine()
                }
        case "audit":
                if a.auditUI != nil {
                        a.auditUI.refresh()
                }
        case "plugins":
                if a.pluginsUI != nil {
                        a.pluginsUI.refresh()
                }
        case "panels":
                if a.panelsUI != nil {
                        a.panelsUI.refresh()
                }
        case "dash":
                if a.dashUI != nil {
                        a.dashUI.refresh()
                }
        case "tasks":
                if a.tasksUI != nil {
                        a.tasksUI.refresh()
                }
        case "hostcard":
                if a.cardUI != nil {
                        a.cardUI.refresh()
                }
        }
}

// refreshNavIcons re-renders sidebar icons: монохромные глифы (v1.19.0) —
// неактивные разделы тёмно-серые, активный — фирменный акцентный цвет.
func (a *application) refreshNavIcons() {
        if a == nil || a.navIcons == nil {
                return
        }
        glibIdle(func() {
                p, _ := paletteOf(store.State.Settings.Theme)
                for id, img := range a.navIcons {
                        color := p.Dim
                        if id == a.active {
                                color = p.Accent
                        }
                        setIcon(img, navIconKind(id), color, 18)
                }
                if a.imgTheme != nil {
                        kind := "moon"
                        if isLight() {
                                kind = "sun"
                        }
                        setIcon(a.imgTheme, kind, p.Dim, 18)
                }
        })
}

// ---------- status bar ----------

func buildStatusBar() gtk.IWidget {
        sb := boxNew(gtk.ORIENTATION_HORIZONTAL, 8)
        addClass(sb, "rastatus")

        dot := labelNew("●")
        addClass(dot, "stdot")
        addClass(dot, "stdot-idle")
        app.statusDot = dot
        app.dotClass = "stdot-idle"

        lbl := labelNew("Готово")
        lbl.SetXAlign(0)
        app.statusLabel = lbl

        pb, _ := gtk.ProgressBarNew()
        pb.SetShowText(true)
        pb.SetText("")
        pb.SetHExpand(false)
        app.progress = pb
        pb.SetSizeRequest(240, 10)

        sb.PackStart(dot, false, false, 0)
        sb.PackStart(lbl, true, true, 4)
        sb.PackEnd(pb, false, false, 0)

        // the status bar is also a convenient grab zone for moving the window
        eb := windowDragBox(sb, nil)
        addClass(eb, "radrag")
        return eb
}

// setDot switches the status dot color class.
func (a *application) setDot(kind string) {
        glibIdle(func() {
                if a.statusDot == nil {
                        return
                }
                removeClass(a.statusDot, a.dotClass)
                cls := "stdot-" + kind
                addClass(a.statusDot, cls)
                a.dotClass = cls
        })
}

// setProgress updates the global progress display; pass (0,0) to clear.
func (a *application) setProgress(done, total int) {
        glibIdle(func() {
                if a.progress == nil {
                        return
                }
                if total <= 0 {
                        a.progress.SetFraction(0)
                        a.progress.SetText("")
                        a.setDot("idle")
                        return
                }
                if done > total {
                        done = total
                }
                a.progress.SetFraction(float64(done) / float64(total))
                a.progress.SetText(fmt.Sprintf("Выполнено %d/%d", done, total))
                a.setDot("run")
        })
}

func (a *application) setStatus(text string) {
        glibIdle(func() {
                if a.statusLabel != nil {
                        a.statusLabel.SetText(text)
                }
        })
}

// ---------- нижняя панель: Выполнение / Вывод / События (v1.9.0) ----------

// buildExecBar создаёт нижнюю панель приложения. Реализация — execpanel.go.
func buildExecBar() gtk.IWidget {
        w := buildExecPanel()
        app.execUI = execPanel
        return w
}

// ---------- main assembly ----------

func buildApp(selftest bool) error {
        win, err := gtk.WindowNew(gtk.WINDOW_TOPLEVEL)
        if err != nil {
                return err
        }
        app = &application{window: win, navBtns: map[string]*gtk.Button{}, navIcons: map[string]*gtk.Image{}}
        win.SetTitle(AppName + " " + AppVersion)
        // NB: размер по умолчанию подстраивается под экран. Раньше окно
        // всегда открывалось 1180×700 и на ноутбуках с невысоким экраном
        // уходило за нижний край — панель «Выполнение/Вывод/События»
        // оставалась за границей рабочего стола.
        defW, defH := 1180, 700
        if scr := win.GetScreen(); scr != nil {
                if rw, rerr := scr.GetRootWindow(); rerr == nil && rw != nil {
                        sw, sh := rw.WindowGetWidth(), rw.WindowGetHeight()
                        if sw > 100 {
                                defW = 1180
                                if defW > sw-60 {
                                        defW = sw - 60
                                }
                        }
                        if sh > 150 {
                                defH = 700
                                if defH > sh-140 {
                                        defH = sh - 140
                                }
                        }
                }
        }
        if defW < 960 {
                defW = 960
        }
        if defH < 560 {
                defH = 560
        }
        win.SetDefaultSize(defW, defH)
        win.SetSizeRequest(880, 520) // можно уменьшать, но не до бесформенности
        win.SetDecorated(false)
        win.SetAppPaintable(true)
        win.SetPosition(gtk.WIN_POS_CENTER)

        if screen := win.GetScreen(); screen != nil {
                if visual, err := screen.GetRGBAVisual(); err == nil && visual != nil {
                        win.SetVisual(visual)
                }
        }
        applyTheme(win)
        if os.Getenv("RA_DEBUG_UI") == "1" {
                dbgInstallLog()
        }

        win.Connect("draw", func(_ *gtk.Window, ctx *cairo.Context) bool {
                p := currentPalette()
                drawRoundedRect(ctx, 0, 0, float64(win.GetAllocatedWidth()), float64(win.GetAllocatedHeight()), 14, p.Bg)
                return false
        })
        setupFramelessBehavior(win)

        win.Connect("destroy", func() {
                app.captureSession()
                if store != nil {
                        _ = store.Save()
                }
                gtk.MainQuit()
        })
        win.Connect("key-press-event", func(_ *gtk.Window, ev *gdk.Event) bool {
                ke := gdk.EventKeyNewFromEvent(ev)
                state := ke.State()
                if state&gdk.CONTROL_MASK != 0 {
                        // v1.25.0 (Этап 2 ТЗ «Новый дизайн»): Ctrl+K — глобальная
                        // палитра команд (palette.go). v1.27.0: работает и в
                        // русской раскладке (K → л), а не только в латинской.
                        if keyIs(ke, gdk.KEY_k, gdk.KEY_Cyrillic_el) {
                                openCommandPalette()
                                return true
                        }
                        if keyIs(ke, gdk.KEY_f, gdk.KEY_Cyrillic_a) && app.hostsUI != nil {
                                app.hostsUI.search.GrabFocus()
                                return true
                        }
                        // Ctrl+1..9 — switch pages
                        kv := uint(ke.KeyVal())
                        pageKeys := []uint{gdk.KEY_1, gdk.KEY_2, gdk.KEY_3, gdk.KEY_4, gdk.KEY_5, gdk.KEY_6, gdk.KEY_7, gdk.KEY_8, gdk.KEY_9}
                        for i := 0; i < len(navItems) && i < len(pageKeys); i++ {
                                if kv == pageKeys[i] {
                                        app.activateNav(navItems[i].id)
                                        return true
                                }
                        }
                }
                return false
        })

        root := boxNew(gtk.ORIENTATION_VERTICAL, 0)
        win.Add(root)
        // контур изменения размера: полосы по периметру позволяют тянуть окно
        // мышью за любой край (см. edgeStrip)
        root.PackStart(edgeStrip("top"), false, false, 0)

        mid := boxNew(gtk.ORIENTATION_HORIZONTAL, 0)
        root.PackStart(mid, true, true, 0)
        mid.PackStart(edgeStrip("left"), false, false, 0)

        content := boxNew(gtk.ORIENTATION_VERTICAL, 0)
        // v1.27.0 (пункт 4 remote.txt — «Ctrl K не работает»): content
        // обёрнут в GtkOverlay — палитра команд стала оверлеем ВНУТРИ
        // главного окна (palette.go). Раньше это было отдельным
        // toplevel-окном, которое под X11 без композитора не
        // перерисовывалось поверх RGBA-окна: вместо палитры — чёрный блок.
        contentOverlay, _ := gtk.OverlayNew()
        mid.PackStart(contentOverlay, true, true, 0)
        contentOverlay.Add(content)
        content.PackStart(buildHeader(), false, false, 0)

        main := boxNew(gtk.ORIENTATION_HORIZONTAL, 0)
        content.PackStart(main, true, true, 0)
        main.PackStart(buildSidebar(), false, false, 0)

        app.pages, _ = gtk.StackNew()
        // v1.13.2: GtkStack по умолчанию homogeneous — КАЖДАЯ страница
        // растягивается до размеров самой крупной (Плейбук требовал
        // 1136×700), и все прочие вкладки рендерились шире/выше вьюпорта:
        // правые карточки («Действия», «Вкл/Выкл») срезались краем окна,
        // нижняя часть страниц уходила под сгиб. Отключение даёт каждой
        // странице её собственный размер: узкие вкладки не «распирает»,
        // широкая (Плейбук) — честно прокручивается.
        app.pages.SetHomogeneous(false)
        app.pages.SetTransitionType(gtk.STACK_TRANSITION_TYPE_CROSSFADE)
        app.pages.SetTransitionDuration(160)
        app.pages.SetMarginStart(10)
        app.pages.SetMarginEnd(10)
        app.pages.SetMarginTop(10)
        app.pages.SetMarginBottom(6)

        // Нижняя панель «Выполнение / Вывод / События» — вертикальная
        // раздвижная область: её высоту можно потянуть мышью, положение
        // запоминается. v1.13.0 (жалоба: «не перемещается вниз»): панель
        // обёрнута в прокрутку с минимальной высотой 100 px — раньше
        // минимум задавал контент вкладки (~260 px), и разделитель
        // упирался, не давая опустить панель. Теперь панель можно
        // сжать почти до заголовка вкладок (контент прокручивается),
        // а также вытянуть почти на всё окно.
        execW := buildExecBar()
        esc, _ := gtk.ScrolledWindowNew(nil, nil)
        esc.SetPolicy(gtk.POLICY_NEVER, gtk.POLICY_AUTOMATIC)
        esc.SetMinContentHeight(90)
        esc.Add(execW)
        // Страницы оборачиваются в прокрутку: иначе минимальный размер
        // контента раздувает окно выше экрана (на Windows-ноутбуках
        // 1366x768 нижняя панель «Выполнение/Вывод/События» целиком
        // уезжала за край — главная жалоба 1.10.0). Теперь окно всегда
        // открывается в запрошенных рамках, а слишком высокий контент
        // страницы прокручивается внутри.
        psc, _ := gtk.ScrolledWindowNew(nil, nil)
        psc.SetPolicy(gtk.POLICY_AUTOMATIC, gtk.POLICY_AUTOMATIC)
        psc.SetMinContentWidth(920)
        psc.SetMinContentHeight(160)
        psc.Add(app.pages)
        app.execSplit = makeVPaned("execbar", psc, esc, 460)
        app.execBottom = esc // v1.22.0: панель можно свернуть (кнопка «Панель»)
        main.PackStart(app.execSplit, true, true, 0)
        content.PackStart(buildStatusBar(), false, false, 0)

        mid.PackEnd(edgeStrip("right"), false, false, 0)
        root.PackEnd(edgeStrip("bottom"), false, false, 0)

        // --- pages ---
        app.hostsUI = newHostsUI()
        app.pages.AddNamed(app.hostsUI.widget, "hosts")
        app.pbUI = newPlaybookUI()
        app.pages.AddNamed(app.pbUI.widget, "playbook")
        app.tplUI = newTemplatesUI()
        app.pages.AddNamed(app.tplUI.widget, "templates")
        app.chainUI = newChainsUI()
        app.pages.AddNamed(app.chainUI.widget, "chains")
        app.schedUI = newSchedUI()
        app.pages.AddNamed(app.schedUI.widget, "sched")
        app.monUI = newMonitorUI()
        app.pages.AddNamed(app.monUI.widget, "monitor")
        app.sftpUI = newSFTPUI()
        app.pages.AddNamed(app.sftpUI.widget, "sftp")
        app.mtUI = newMultiTermUI()
        app.pages.AddNamed(app.mtUI.widget, "multiterm")
        app.repUI = newReportsUI()
        app.pages.AddNamed(app.repUI.widget, "reports")
        app.auditUI = newAuditUI()
        app.pages.AddNamed(app.auditUI.widget, "audit")
        app.pluginsUI = newPluginsUI()
        app.pages.AddNamed(app.pluginsUI.widget, "plugins")
        app.panelsUI = newPanelsUI()
        app.pages.AddNamed(app.panelsUI.widget, "panels")

        // v1.25.0 «Enterprise Desktop 2.0»: новые страницы — «Обзор»
        // (стартовая, как в макете), «Центр задач» и карточка компьютера
        // (hostcard открывается кликом по имени хоста, вне навигации).
        app.dashUI = newDashUI()
        app.pages.AddNamed(app.dashUI.widget, "dash")
        app.tasksUI = newTasksUI()
        app.pages.AddNamed(app.tasksUI.widget, "tasks")
        app.cardUI = newHostCardUI()
        app.pages.AddNamed(app.cardUI.widget, "hostcard")

        app.activateNav("dash")
        // v1.27.0: оверлей палитры команд Ctrl+K строится после всех страниц
        buildPaletteOverlay(contentOverlay)
        // восстановление последней сессии: геометрия окна, активная вкладка,
        // выбор хостов и группы (сохраняются при выходе — appQuit/destroy)
        app.restoreSession(selftest)
        win.ShowAll()
        // v1.27.0: ShowAll открывает и оверлей палитры — гасим его сразу
        // (дальше палитра появляется только по Ctrl+K / клику по поиску)
        paletteClose()
        // положения разделителей восстанавливаем после первого выделения
        restorePanedPositions()

        if selftest {
                glib.TimeoutAdd(900, func() bool {
                        gtk.MainQuit()
                        return false
                })
        }
        return nil
}

// refreshAfterUnlock перезагружает все данные-вкладки после разблокировки
// зашифрованного хранилища.
func (a *application) refreshAfterUnlock() {
        if a.hostsUI != nil {
                a.hostsUI.refreshAll()
        }
        if a.pbUI != nil {
                a.pbUI.refresh()
        }
        if a.tplUI != nil {
                a.tplUI.refresh()
        }
        if a.chainUI != nil {
                a.chainUI.refresh()
        }
        if a.schedUI != nil {
                a.schedUI.refresh()
        }
        if a.repUI != nil {
                a.repUI.refresh()
        }
        if a.auditUI != nil {
                a.auditUI.refresh()
        }
        if a.dashUI != nil {
                a.dashUI.refresh()
        }
        if a.tasksUI != nil {
                a.tasksUI.refresh()
        }
        if a.sftpUI != nil {
                a.sftpUI.refreshHosts()
        }
        logf("ok", "📂 Данные загружены: хостов %d, шаблонов %d, расписаний %d",
                len(store.State.Hosts), len(store.State.Templates), len(store.State.Schedules))
}

// ---------- screenshots (self-documenting UI verification) ----------

// selectFirstRow выделяет первую запись списка — для скриншотов,
// чтобы снимок показывал раскрашенный состав шаблона/цепочки.
func selectFirstRow(tv *gtk.TreeView) {
        if tv == nil {
                return
        }
        sel, err := tv.GetSelection()
        if err != nil || sel == nil {
                return
        }
        m, err := tv.GetModel()
        if err != nil || m == nil {
                return
        }
        ls, ok := m.(*gtk.ListStore)
        if !ok {
                return
        }
        iter, ok := ls.GetIterFirst()
        if !ok || iter == nil {
                return
        }
        sel.SelectIter(iter)
}

// captureSeq switches pages one by one and saves window PNGs into dir.
func (a *application) captureSeq(dir string, i int) {
        if i >= len(navItems) {
                gtk.MainQuit()
                return
        }
        it := navItems[i]
        a.activateNav(it.id)
        // выбор первой записи — снимок показывает раскрашенный состав
        switch it.id {
        case "templates":
                if a.tplUI != nil {
                        selectFirstRow(a.tplUI.tree)
                }
        case "chains":
                if a.chainUI != nil {
                        selectFirstRow(a.chainUI.tree)
                }
        }
        if os.Getenv("RA_DEBUG_UI") == "1" {
                fmt.Printf("DBG=== page %s ===\n", it.id)
                dbgDumpC(a.window)
        }
        glibTimeout(420, func() bool {
                w, h := a.window.GetAllocatedWidth(), a.window.GetAllocatedHeight()
                if gwin, err := a.window.GetWindow(); err == nil && gwin != nil {
                        if pb, err := gwin.PixbufGetFromWindow(0, 0, w, h); err == nil && pb != nil {
                                fn := filepath.Join(dir, fmt.Sprintf("page_%02d_%s.png", i+1, it.id))
                                if err := pb.SavePNG(fn, 4); err != nil {
                                        fmt.Fprintln(os.Stderr, "shot:", err)
                                } else {
                                        fmt.Println("shot:", fn)
                                }
                        } else if err != nil {
                                fmt.Fprintln(os.Stderr, "grab:", err)
                        }
                }
                glibTimeout(80, func() bool {
                        a.captureSeq(dir, i+1)
                        return false
                })
                return false
        })
}

func appQuit() {
        if app != nil {
                app.captureSession()
        }
        if store != nil {
                _ = store.Save()
        }
        gtk.MainQuit()
}

// ---------- сохранение и восстановление сессии ----------

// captureSession запоминает геометрию окна, активную вкладку, выбранных
// хостов и выбранную группу — чтобы при следующем запуске приложение
// выглядело так же, как при закрытии.
func (a *application) captureSession() {
        if a == nil || a.window == nil || store == nil {
                return
        }
        w, h := a.window.GetSize()
        x, y := a.window.GetPosition()
        savePanedPositions()
        store.State.Session = SessionState{
                W: w, H: h, X: x, Y: y,
                Maximized:     a.maximized,
                Nav:           a.active,
                SelectedHosts: a.hostsUI.selectedHosts(),
                Group:         a.hostsUI.lastGroup,
        }
}

// restoreSession применяет сохранённую сессию (если она есть).
func (a *application) restoreSession(selftest bool) {
        if selftest || store == nil {
                return
        }
        s := store.State.Session
        if s.W > 200 && s.H > 150 {
                // восстановленный размер ограничиваем текущим экраном: после смены
                // монитора окно не должно «вываться» за пределы рабочего стола
                if scr := a.window.GetScreen(); scr != nil {
                        if rw, rerr := scr.GetRootWindow(); rerr == nil && rw != nil {
                                sw, sh := rw.WindowGetWidth(), rw.WindowGetHeight()
                                if s.W > sw-40 {
                                        s.W = sw - 40
                                }
                                if s.H > sh-90 {
                                        s.H = sh - 90
                                }
                        }
                }
                if s.W < 960 {
                        s.W = 960
                }
                if s.H < 560 {
                        s.H = 560
                }
                a.window.Resize(s.W, s.H)
                if s.X > -2000 && s.Y > -2000 {
                        a.window.Move(s.X, s.Y)
                }
        }
        if s.Maximized {
                a.maximized = true
                a.window.Maximize()
        }
        // RA_SHOT_GEOM=ШИРxВЫС — фиксированный размер окна (для скриншотов
        // руководства: под Xvfb нет оконного менеджера, и сохранённая с
        // большого монитора геометрия «вывалится» за экран). Применяем
        // ПОСЛЕ восстановления сессии — иначе оно перебивается.
        if gs := os.Getenv("RA_SHOT_GEOM"); gs != "" {
                var gw, gh int
                if _, err := fmt.Sscanf(gs, "%dx%d", &gw, &gh); err == nil && gw >= 800 && gh >= 500 {
                        a.maximized = false
                        a.window.Unmaximize()
                        a.window.Resize(gw, gh)
                        a.window.Move(20, 20)
                }
        }
        if s.Nav != "" {
                for _, it := range navItems {
                        if it.id == s.Nav {
                                a.activateNav(s.Nav)
                                break
                        }
                }
        }
        if a.hostsUI != nil {
                a.hostsUI.restoreSession(s)
        }
}

func fileExists(p string) bool {
        _, err := os.Stat(p)
        return err == nil
}

