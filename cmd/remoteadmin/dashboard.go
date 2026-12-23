package main

// dashboard.go — страница «Обзор» (v1.25.0, Этап 3 ТЗ «Новый дизайн»,
// макет remoteadmin3.html): стартовая сводка инфраструктуры —
// стат-плитки, кольца нагрузки, списки проблемных хостов и последних
// операций, ближайшие задачи, распределение по группам и быстрые
// действия. Состав и порядок секций настраиваются в диалоге «Виджеты»
// и хранятся в Settings.DashWidgets (WidgetConfig, state.go).
//
// Потокобезопасность: refresh() вызывается только в главном потоке GTK
// (activateNav, glibIdle); история мониторинга читается под мьютексом
// монитора (app.monUI.mu); draw-колбэки берут актуальные данные в момент
// отрисовки, поэтому перерисовка безопасна в любой момент.

import (
	"fmt"
	"math"
	"sort"
	"strconv"

	"github.com/gotk3/gotk3/cairo"
	"github.com/gotk3/gotk3/gdk"
	"github.com/gotk3/gotk3/gtk"
	"github.com/gotk3/gotk3/pango"
)

// dashWidgetOrder — все виджеты «Обзора» в порядке по умолчанию
// (используется, когда Settings.DashWidgets ещё не задан).
var dashWidgetOrder = []string{"metrics", "attention", "recent", "sched", "os", "actions"}

// dashWidgetTitles — человекочитаемые названия виджетов (диалог «Виджеты»).
var dashWidgetTitles = map[string]string{
	"metrics":   "Нагрузка инфраструктуры",
	"attention": "Требуют внимания",
	"recent":    "Последние операции",
	"sched":     "Ближайшие задачи",
	"os":        "Компьютеры по группам",
	"actions":   "Быстрые действия",
}

// DashUI — страница «Обзор» (v1.25.0). Шапка и стат-плитки создаются
// один раз; content пересобирается в rebuild() по конфигурации виджетов.
type DashUI struct {
	widget  gtk.IWidget
	content *gtk.Box // перестраиваемая часть страницы (под стат-плитками)

	// стат-плитки: числа обновляются в refresh() без пересоздания
	numTotal, numOnline, numOffline, numProblem *gtk.Label
	capTotal, capOnline                         *gtk.Label

	// графики пересоздаются при rebuild(); таймер «живых» колец берёт
	// актуальные указатели из полей — ссылка всегда на живой виджет
	chartMetrics *gtk.DrawingArea
	chartOs      *gtk.DrawingArea
}

// newDashUI — конструктор страницы «Обзор».
func newDashUI() *DashUI {
	u := &DashUI{}
	root := boxNew(gtk.ORIENTATION_VERTICAL, 10)
	root.SetMarginStart(12)
	root.SetMarginEnd(12)
	root.SetMarginTop(12)
	root.SetMarginBottom(12)

	root.PackStart(u.buildPageHead(), false, false, 0)
	root.PackStart(u.buildStatGrid(), false, false, 0)

	sc := scrolled(nil, 0)
	sc.SetVExpand(true)
	u.content = boxNew(gtk.ORIENTATION_VERTICAL, 12)
	sc.Add(u.content)
	root.PackStart(sc, true, true, 0)

	u.widget = root
	u.refresh()

	// «живые» кольца нагрузки: перерисовка раз в 5 с (интервал мониторинга
	// по умолчанию). Таймер только QueueDraw — данные читает draw-колбэк.
	glibTimeout(5000, func() bool {
		u.queueCharts()
		return true
	})
	return u
}

// refresh — обновление страницы: пересчёт стат-плиток и полная
// пересборка секций (вызовы нечастые, страницы статические).
func (u *DashUI) refresh() {
	if u == nil || u.widget == nil {
		return
	}
	u.updateStats()
	u.rebuild()
	u.queueCharts()
}

// queueCharts — перерисовка графиков. Указатели читаются из полей
// в момент срабатывания, поэтому всегда относятся к живым виджетам
// (rebuild заменяет их в главном потоке вместе с контентом).
func (u *DashUI) queueCharts() {
	if u.chartMetrics != nil {
		u.chartMetrics.QueueDraw()
	}
	if u.chartOs != nil {
		u.chartOs.QueueDraw()
	}
}

// rebuild — очистка content и сборка секций по порядку конфигурации.
func (u *DashUI) rebuild() {
	if u.content == nil {
		return
	}
	// очистка контейнера (паттерн webpanels.go: GetChildren().Foreach + Remove)
	u.content.GetChildren().Foreach(func(item interface{}) {
		if w, ok := item.(*gtk.Widget); ok {
			u.content.Remove(w)
		}
	})
	u.chartMetrics, u.chartOs = nil, nil

	added := false
	for _, def := range dashConfigList() {
		if !def.visible {
			continue
		}
		var w gtk.IWidget
		switch def.id {
		case "metrics":
			w = u.buildMetricsCard()
		case "attention":
			w = u.buildAttentionCard()
		case "recent":
			w = u.buildRecentCard()
		case "sched":
			w = u.buildSchedCard()
		case "os":
			w = u.buildOsCard()
		case "actions":
			w = u.buildActionsCard()
		}
		if w == nil {
			continue
		}
		u.content.PackStart(w, false, false, 0)
		added = true
	}
	if !added {
		empty := labelNew("Все виджеты «Обзора» скрыты — включите их в диалоге «Виджеты»")
		addClass(empty, "dim")
		u.content.PackStart(empty, false, false, 0)
	}
	u.content.ShowAll()
}

// ---------- шапка и стат-плитки ----------

// buildPageHead — шапка страницы (.rapagehead): заголовок, кнопки
// «Виджеты»/«Обновить» и главная кнопка «Хосты».
func (u *DashUI) buildPageHead() gtk.IWidget {
	head := boxNew(gtk.ORIENTATION_HORIZONTAL, 8)
	addClass(head, "rapagehead")

	tv := boxNew(gtk.ORIENTATION_VERTICAL, 0)
	title := labelNew("Обзор инфраструктуры")
	addClass(title, "big")
	sub := labelNew("Рабочее пространство администратора")
	addClass(sub, "dim")
	tv.PackStart(title, false, false, 0)
	tv.PackStart(sub, false, false, 0)
	head.PackStart(tv, false, false, 0)

	// распорка — прижимает кнопки вправо
	head.PackStart(boxNew(gtk.ORIENTATION_HORIZONTAL, 0), true, true, 0)

	btnW := buttonNew("Виджеты")
	addClass(btnW, "flat")
	btnW.SetTooltipText("Настроить виджеты обзора: состав и порядок")
	btnW.Connect("clicked", func() { u.widgetsDialog() })
	head.PackStart(btnW, false, false, 0)

	btnRef := buttonNew("Обновить")
	addClass(btnRef, "flat")
	btnRef.SetTooltipText("Обновить сводку")
	btnRef.Connect("clicked", func() { u.refresh() })
	head.PackStart(btnRef, false, false, 0)

	btnHosts := NewPrimaryButton("Хосты", "server")
	btnHosts.SetTooltipText("Перейти к списку компьютеров")
	btnHosts.Connect("clicked", func() { app.activateNav("hosts") })
	head.PackStart(btnHosts, false, false, 0)
	return head
}

// statCard — кликабельная стат-плитка: значок в цветном квадрате
// (.dashicon), крупное число (.dashnum) и подпись. Клик открывает
// «Хосты» с соответствующим фильтром статуса.
func (u *DashUI) statCard(iconKind, iconCol, title, numText, capText, filter string) (*gtk.EventBox, *gtk.Label, *gtk.Label) {
	row := boxNew(gtk.ORIENTATION_HORIZONTAL, 12)
	addClass(row, "racard")
	row.SetHExpand(true)

	icoBox := boxNew(gtk.ORIENTATION_VERTICAL, 0)
	addClass(icoBox, "dashicon")
	icoBox.SetVAlign(gtk.ALIGN_CENTER)
	img, _ := gtk.ImageNew()
	setIcon(img, iconKind, iconCol, 20)
	icoBox.PackStart(img, false, false, 0)
	row.PackStart(icoBox, false, false, 0)

	col := boxNew(gtk.ORIENTATION_VERTICAL, 0)
	col.SetVAlign(gtk.ALIGN_CENTER)
	t := labelNew(title)
	addClass(t, "dim")
	t.SetXAlign(0)
	num := labelNew(numText)
	addClass(num, "dashnum")
	num.SetXAlign(0)
	capL := labelNew(capText)
	addClass(capL, "dim")
	capL.SetXAlign(0)
	col.PackStart(t, false, false, 0)
	col.PackStart(num, false, false, 0)
	col.PackStart(capL, false, false, 0)
	row.PackStart(col, false, false, 0)

	eb, err := gtk.EventBoxNew()
	if err != nil {
		return nil, num, capL
	}
	eb.Add(row)
	eb.Connect("button-press-event", func(_ *gtk.EventBox, ev *gdk.Event) bool {
		be := gdk.EventButtonNewFromEvent(ev)
		if be.Button() != gdk.BUTTON_PRIMARY {
			return false
		}
		app.activateNav("hosts")
		if app.hostsUI != nil {
			app.hostsUI.ApplyStatusFilter(filter)
		}
		return true
	})
	return eb, num, capL
}

// buildStatGrid — сетка из 4 стат-плиток (см. макет .grid4).
func (u *DashUI) buildStatGrid() gtk.IWidget {
	grid, _ := gtk.GridNew()
	grid.SetColumnSpacing(12)
	grid.SetRowSpacing(12)
	grid.SetColumnHomogeneous(true)
	p := currentPalette()

	cards := []struct {
		kind, iconCol, title, num, cap, filter string
	}{
		{"server", p.Info, "Всего компьютеров", "0", "", "all"},
		{"pulse", p.Ok, "Доступны", "0", "", "online"},
		{"power", p.Danger, "Недоступны", "0", "Нет подключения", "offline"},
		{"bell", p.Warn, "Требуют внимания", "0", "Превышены пороги", "problem"},
	}
	for i, c := range cards {
		eb, num, capL := u.statCard(c.kind, c.iconCol, c.title, c.num, c.cap, c.filter)
		if eb == nil {
			continue
		}
		grid.Attach(eb, i, 0, 1, 1)
		switch i {
		case 0:
			u.numTotal, u.capTotal = num, capL
		case 1:
			u.numOnline, u.capOnline = num, capL
		case 2:
			u.numOffline = num
		case 3:
			u.numProblem = num
		}
	}
	return grid
}

// updateStats — пересчёт чисел стат-плиток по текущему состоянию хостов
// (Status: ok/run — доступны, fail — нет, warn — внимание).
func (u *DashUI) updateStats() {
	total, online, offline, problem := 0, 0, 0, 0
	for _, h := range store.State.Hosts {
		total++
		switch h.Status {
		case "ok", "run":
			online++
		case "fail":
			offline++
		case "warn":
			problem++
		}
	}
	if u.numTotal != nil {
		u.numTotal.SetText(strconv.Itoa(total))
	}
	if u.capTotal != nil {
		u.capTotal.SetText(dashPluralGroups(len(store.GroupCounts())))
	}
	if u.numOnline != nil {
		u.numOnline.SetText(strconv.Itoa(online))
	}
	if u.capOnline != nil {
		pct := 0.0
		if total > 0 {
			pct = float64(online) / float64(total) * 100
		}
		u.capOnline.SetText(fmt.Sprintf("%.1f%% от всех", pct))
	}
	if u.numOffline != nil {
		u.numOffline.SetText(strconv.Itoa(offline))
	}
	if u.numProblem != nil {
		u.numProblem.SetText(strconv.Itoa(problem))
	}
}

// dashPluralGroups — «1 группа / 2 группы / 5 групп» (русские формы).
func dashPluralGroups(n int) string {
	switch {
	case n%10 == 1 && n%100 != 11:
		return fmt.Sprintf("%d группа", n)
	case n%10 >= 2 && n%10 <= 4 && (n%100 < 12 || n%100 > 14):
		return fmt.Sprintf("%d группы", n)
	}
	return fmt.Sprintf("%d групп", n)
}

// ---------- каркас карточек ----------

// dashFlatBtn — плоская текстовая кнопка («Все проблемы →» и т.п.).
func dashFlatBtn(label string, fn func()) *gtk.Button {
	b := buttonNew(label)
	addClass(b, "flat")
	b.Connect("clicked", func() { fn() })
	return b
}

// dashNavButton — плоская кнопка с значком и подписью (переход в раздел).
func dashNavButton(kind, text, navID string, p palette) *gtk.Button {
	b, _ := gtk.ButtonNew()
	addClass(b, "flat")
	row := boxNew(gtk.ORIENTATION_HORIZONTAL, 6)
	img, _ := gtk.ImageNew()
	setIcon(img, kind, p.Dim, 16)
	row.PackStart(img, false, false, 0)
	row.PackStart(labelNew(text), false, false, 0)
	b.Add(row)
	b.Connect("clicked", func() { app.activateNav(navID) })
	return b
}

// widgetCard — карточка виджета: заголовок + опциональная кнопка-действие
// справа; возвращает и карточку, и контейнер содержимого.
func (u *DashUI) widgetCard(title, action string, actionFn func()) (*gtk.Box, *gtk.Box) {
	card := NewCard()
	head := boxNew(gtk.ORIENTATION_HORIZONTAL, 6)
	head.PackStart(NewCardTitle(title), false, false, 0)
	if action != "" && actionFn != nil {
		head.PackStart(boxNew(gtk.ORIENTATION_HORIZONTAL, 0), true, true, 0)
		head.PackStart(dashFlatBtn(action, actionFn), false, false, 0)
	}
	body := boxNew(gtk.ORIENTATION_VERTICAL, 8)
	card.PackStart(head, false, false, 0)
	card.PackStart(body, false, false, 0)
	return card, body
}

// dashItemRow — строка списка: значок, двухстрочный текст (имя + подпись),
// цветной бейдж справа. Вся строка кликабельна (onClick != nil).
func dashItemRow(iconKind, iconCol, title, sub, badgeText, badgeCls string, onClick func()) gtk.IWidget {
	row := boxNew(gtk.ORIENTATION_HORIZONTAL, 10)
	img, _ := gtk.ImageNew()
	setIcon(img, iconKind, iconCol, 18)
	row.PackStart(img, false, false, 0)

	col := boxNew(gtk.ORIENTATION_VERTICAL, 0)
	name := labelNew("")
	name.SetMarkup("<b>" + xmlEscapeStr(title) + "</b>")
	name.SetXAlign(0)
	col.PackStart(name, false, false, 0)
	if sub != "" {
		dim := labelNew(sub)
		addClass(dim, "dim")
		dim.SetXAlign(0)
		dim.SetEllipsize(pango.ELLIPSIZE_END)
		col.PackStart(dim, false, false, 0)
	}
	row.PackStart(col, true, true, 0)

	if badgeText != "" {
		row.PackStart(NewBadge(badgeText, badgeCls), false, false, 0)
	}

	if onClick == nil {
		return row
	}
	// кликабельная строка: GtkBox не получает события мыши —
	// оборачиваем в EventBox (паттерн windowDragBox, ui.go)
	eb, err := gtk.EventBoxNew()
	if err != nil {
		return row
	}
	eb.Add(row)
	eb.Connect("button-press-event", func(_ *gtk.EventBox, ev *gdk.Event) bool {
		be := gdk.EventButtonNewFromEvent(ev)
		if be.Button() != gdk.BUTTON_PRIMARY {
			return false
		}
		onClick()
		return true
	})
	return eb
}

// monLastPoints — снимок последних замеров мониторинга: ip → точка.
// Чтение app.monUI.hist — только под мьютексом монитора.
func (u *DashUI) monLastPoints() map[string]monHist {
	out := map[string]monHist{}
	if app == nil || app.monUI == nil {
		return out
	}
	app.monUI.mu.Lock()
	for ip, h := range app.monUI.hist {
		if len(h) > 0 {
			out[ip] = h[len(h)-1]
		}
	}
	app.monUI.mu.Unlock()
	return out
}

// ---------- виджеты страницы ----------

// buildMetricsCard — «Нагрузка инфраструктуры»: три кольца CPU/RAM/диск
// со средними значениями по последним замерам всех хостов.
func (u *DashUI) buildMetricsCard() gtk.IWidget {
	// v1.26.0 (доработка Б1.2): заголовок слева + ссылка «В мониторинг →»
	card, body := u.widgetCard("Нагрузка инфраструктуры", "В мониторинг →", func() {
		app.activateNav("monitor")
	})
	chart, _ := gtk.DrawingAreaNew()
	chart.SetSizeRequest(-1, 150)
	addClass(chart, "monchart")
	u.chartMetrics = chart
	chart.Connect("draw", func(_ *gtk.DrawingArea, ctx *cairo.Context) bool {
		u.drawMetrics(ctx, chart)
		return false
	})
	body.PackStart(chart, true, true, 0)
	return card
}

// drawMetrics — draw-колбэк колец нагрузки. Средние считаются в момент
// отрисовки из последних точек каждого хоста (под мьютексом монитора).
func (u *DashUI) drawMetrics(ctx *cairo.Context, da *gtk.DrawingArea) {
	w := float64(da.GetAllocatedWidth())
	h := float64(da.GetAllocatedHeight())
	if w < 90 || h < 60 {
		return
	}
	p := currentPalette()

	// средние по последним точкам всех хостов с историей
	cpu, ram, disk, n := 0.0, 0.0, 0.0, 0
	if app != nil && app.monUI != nil {
		app.monUI.mu.Lock()
		for _, hist := range app.monUI.hist {
			if len(hist) == 0 {
				continue
			}
			last := hist[len(hist)-1]
			cpu += last.cpu
			ram += last.ram
			disk += last.disk
			n++
		}
		app.monUI.mu.Unlock()
	}

	if n == 0 {
		// данных ещё нет — бледная подсказка в центре
		cairoSource(ctx, p.Faint)
		ctx.SetFontSize(11)
		cairoShowCentered(ctx, "Нет данных — включите автообновление мониторинга", w/2, h/2)
		return
	}
	cpu, ram, disk = cpu/float64(n), ram/float64(n), disk/float64(n)

	radius := h/2 - 20
	if radius > 56 {
		radius = 56
	}
	if radius < 16 {
		return
	}
	cy := h/2 - 8
	rings := []struct {
		col string
		val float64
		txt string
	}{
		{p.Accent, cpu, "CPU"},
		{p.Info, ram, "RAM"},
		{p.Warn, disk, "Диск"},
	}
	// v1.26.0 (доработка Б1.2): кольца компактно слева, справа — мини-список
	// «Топ-3 хоста по нагрузке» (на широких экранах заполняет пустоту)
	tops := u.topLoadedHosts(3)
	spacing := 2 * (radius + 16)
	cairoSource(ctx, p.Dim)
	ctx.SetFontSize(10)
	for i, rg := range rings {
		cx := radius + 22 + float64(i)*spacing
		drawRingGauge(ctx, cx, cy, radius, rg.val/100, rg.col, fmt.Sprintf("%.0f%%", rg.val))
		cairoSource(ctx, p.Dim)
		ctx.SetFontSize(10)
		cairoShowCentered(ctx, rg.txt, cx, cy+radius+13)
	}
	tx := spacing*3 + 36
	if tx+230 <= w && len(tops) > 0 {
		cairoSource(ctx, p.Dim)
		ctx.SetFontSize(10)
		ctx.MoveTo(tx, cy-radius+6)
		ctx.ShowText("Топ-3 хоста по нагрузке:")
		yy := cy - radius + 24
		for _, t := range tops {
			col := p.Ok
			if t.load >= 90 {
				col = p.Danger
			} else if t.load >= 70 {
				col = p.Warn
			}
			ctx.SetSourceRGBA(hexToRGBA(col))
			ctx.Arc(tx+4, yy-3, 3, 0, 2*3.14159)
			ctx.Fill()
			cairoSource(ctx, p.Text)
			ctx.SetFontSize(10)
			ctx.MoveTo(tx+12, yy)
			ctx.ShowText(t.label)
			cairoSource(ctx, p.Dim)
			ctx.SetFontSize(10)
			ctx.ShowText(fmt.Sprintf(" — %s %.0f%%", t.kind, t.load))
			yy += 17
		}
	}
}

// topLoadedHosts — n самых нагруженных хостов по последней точке
// мониторинга (максимум из CPU/RAM/диска).
func (u *DashUI) topLoadedHosts(n int) []struct {
	label string
	kind  string
	load  float64
} {
	if app == nil || app.monUI == nil {
		return nil
	}
	type th struct {
		ip              string
		cpu, ram, disk  float64
	}
	var list []th
	app.monUI.mu.Lock()
	for ip, hist := range app.monUI.hist {
		if len(hist) == 0 {
			continue
		}
		last := hist[len(hist)-1]
		list = append(list, th{ip, last.cpu, last.ram, last.disk})
	}
	app.monUI.mu.Unlock()
	// нагрузка = максимум из трёх метрик
	sort.SliceStable(list, func(i, j int) bool {
		mi := func(t th) float64 { return maxF(t.cpu, maxF(t.ram, t.disk)) }
		return mi(list[i]) > mi(list[j])
	})
	if len(list) > n {
		list = list[:n]
	}
	out := make([]struct {
		label string
		kind  string
		load  float64
	}, 0, len(list))
	for _, t := range list {
		label := t.ip
		if h := store.FindHost(t.ip); h != nil {
			label = h.DisplayName()
		}
		kind, load := "CPU", t.cpu
		if t.ram > load {
			kind, load = "RAM", t.ram
		}
		if t.disk > load {
			kind, load = "Диск", t.disk
		}
		out = append(out, struct {
			label string
			kind  string
			load  float64
		}{label, kind, load})
	}
	return out
}

// maxF — максимум двух чисел (локально: пакетный min затеняет builtin).
func maxF(x, y float64) float64 {
	if x > y {
		return x
	}
	return y
}

// buildAttentionCard — «Требуют внимания»: до 6 хостов — недоступные
// (fail), со статусом warn или нагрузкой ≥90% по CPU/RAM/диску.
func (u *DashUI) buildAttentionCard() gtk.IWidget {
	card, body := u.widgetCard("Требуют внимания", "Все проблемы →", func() {
		app.activateNav("hosts")
		if app.hostsUI != nil {
			app.hostsUI.ApplyStatusFilter("problem")
		}
	})
	p := currentPalette()
	lastPts := u.monLastPoints()

	type attRow struct {
		ip, reason string
		sev        int // 0 — недоступен, 1 — нагрузка/warn
	}
	var rows []attRow
	for _, h := range store.State.Hosts {
		sev, reason := -1, ""
		if h.Status == "fail" {
			sev, reason = 0, "Недоступен"
		}
		if sev < 0 {
			if lp, ok := lastPts[h.IP]; ok {
				for _, m := range []struct {
					val float64
					txt string
				}{{lp.cpu, "CPU"}, {lp.ram, "RAM"}, {lp.disk, "Диск"}} {
					if m.val >= 90 {
						sev = 1
						reason = fmt.Sprintf("%s %.0f%%", m.txt, m.val)
						break
					}
				}
			}
		}
		if sev < 0 && h.Status == "warn" {
			sev, reason = 1, "Превышены пороги"
		}
		if sev < 0 {
			continue
		}
		rows = append(rows, attRow{ip: h.IP, reason: reason, sev: sev})
	}
	// недоступные — первыми
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].sev < rows[j].sev })

	shown := 0
	for _, r := range rows {
		if shown >= 6 {
			break
		}
		h := store.FindHost(r.ip)
		name, grp := r.ip, ""
		if h != nil {
			name = h.DisplayName()
			grp = h.Group
		}
		iconKind, iconCol, badgeCls := "bell", p.Warn, "yellow"
		if r.sev == 0 {
			iconKind, iconCol, badgeCls = "server", p.Danger, "red"
		}
		sub := grp
		if grp != "" {
			sub += " · "
		}
		sub += r.ip
		ip := r.ip
		row := dashItemRow(iconKind, iconCol, name, sub, r.reason, badgeCls, func() {
			// открытие карточки компьютера (showFor добавляется агентом host_card.go)
			if app.cardUI != nil {
				app.cardUI.showFor(ip)
			}
			app.activateNav("hostcard")
		})
		// v1.26.0 (доработка Б2.1): при наведении на строку — мини-кнопки
		// терминал / SFTP / карточка
		body.PackStart(hoverQuickRow(row, ip), false, false, 0)
		shown++
	}
	if shown == 0 {
		empty := labelNew("Проблем нет")
		addClass(empty, "dim")
		body.PackStart(empty, false, false, 0)
	}
	return card
}

// buildRecentCard — «Последние операции»: до 5 свежих записей журнала
// (новые первыми — обход с конца, как в ReportsUI.refresh).
func (u *DashUI) buildRecentCard() gtk.IWidget {
	card, body := u.widgetCard("Последние операции", "Все задачи →", func() {
		app.activateNav("tasks")
	})
	p := currentPalette()
	reps := store.State.Reports
	shown := 0
	for i := len(reps) - 1; i >= 0 && shown < 5; i-- {
		r := reps[i]
		cls := "green"
		switch r.Status {
		case "WARN":
			cls = "yellow"
		case "FAIL":
			cls = "red"
		}
		sub := r.Time
		if r.Host != "" {
			sub += " · " + r.Host
		}
		body.PackStart(dashItemRow("doc", p.Dim, r.Task, sub, r.Status, cls, nil), false, false, 0)
		shown++
	}
	if shown == 0 {
		empty := labelNew("Операций пока нет")
		addClass(empty, "dim")
		body.PackStart(empty, false, false, 0)
	}
	return card
}

// buildSchedCard — «Ближайшие задачи»: до 5 расписаний (включённые
// первыми), справа — время следующего запуска (nextRunText).
func (u *DashUI) buildSchedCard() gtk.IWidget {
	card, body := u.widgetCard("Ближайшие задачи", "Планировщик →", func() {
		app.activateNav("sched")
	})
	p := currentPalette()
	scheds := append([]Schedule(nil), store.State.Schedules...)
	sort.SliceStable(scheds, func(i, j int) bool {
		return scheds[i].Enabled && !scheds[j].Enabled
	})
	shown := 0
	for _, s := range scheds {
		if shown >= 5 {
			break
		}
		sub := s.Template
		if sub != "" {
			sub += " · "
		}
		sub += s.Group
		row := boxNew(gtk.ORIENTATION_HORIZONTAL, 10)
		img, _ := gtk.ImageNew()
		setIcon(img, "clock", p.Info, 18)
		row.PackStart(img, false, false, 0)
		col := boxNew(gtk.ORIENTATION_VERTICAL, 0)
		name := labelNew("")
		name.SetMarkup("<b>" + xmlEscapeStr(s.Name) + "</b>")
		name.SetXAlign(0)
		col.PackStart(name, false, false, 0)
		dim := labelNew(sub)
		addClass(dim, "dim")
		dim.SetXAlign(0)
		dim.SetEllipsize(pango.ELLIPSIZE_END)
		col.PackStart(dim, false, false, 0)
		row.PackStart(col, true, true, 0)
		nx := labelNew("")
		// время следующего запуска — жирным моноширинным (как .mono в макете)
		nx.SetMarkup("<span font_family=\"monospace\"><b>" + xmlEscapeStr(nextRunText(s)) + "</b></span>")
		row.PackStart(nx, false, false, 0)
		body.PackStart(row, false, false, 0)
		shown++
	}
	if shown == 0 {
		empty := labelNew("Расписаний нет")
		addClass(empty, "dim")
		body.PackStart(empty, false, false, 0)
	}
	return card
}

// dashGroupKeys — группы по убыванию числа компьютеров (при равенстве —
// по алфавиту). Один и тот же порядок используется в диаграмме и легенде,
// поэтому цвета секторов совпадают с точками легенды.
func dashGroupKeys(counts map[string]int) []string {
	keys := make([]string, 0, len(counts))
	for g := range counts {
		keys = append(keys, g)
	}
	sort.SliceStable(keys, func(i, j int) bool {
		if counts[keys[i]] != counts[keys[j]] {
			return counts[keys[i]] > counts[keys[j]]
		}
		return keys[i] < keys[j]
	})
	return keys
}

// buildOsCard — «Компьютеры по группам»: кольцевая диаграмма
// store.GroupCounts() + легенда GtkLabel-ами справа.
func (u *DashUI) buildOsCard() gtk.IWidget {
	card, body := u.widgetCard("Компьютеры по группам", "", nil)
	p := currentPalette()

	row := boxNew(gtk.ORIENTATION_HORIZONTAL, 12)
	chart, _ := gtk.DrawingAreaNew()
	chart.SetSizeRequest(190, 150)
	addClass(chart, "monchart")
	u.chartOs = chart
	chart.Connect("draw", func(_ *gtk.DrawingArea, ctx *cairo.Context) bool {
		u.drawGroupsDonut(ctx, chart)
		return false
	})
	row.PackStart(chart, false, false, 0)

	// легенда: цветной кружок ● + имя группы + число компьютеров
	legend := boxNew(gtk.ORIENTATION_VERTICAL, 4)
	counts := store.GroupCounts()
	keys := dashGroupKeys(counts)
	fallback := []string{p.Accent, p.Ok, p.Warn, p.Info, p.Dim}
	for i, g := range keys {
		disp := g
		if disp == "" {
			disp = "Без группы"
		}
		col := groupColor(g)
		if col == "" {
			col = fallback[i%len(fallback)]
		}
		lbl := labelNew("")
		lbl.SetMarkup(fmt.Sprintf("<span foreground=\"%s\">●</span> %s — <b>%d</b>",
			col, xmlEscapeStr(disp), counts[g]))
		lbl.SetXAlign(0)
		legend.PackStart(lbl, false, false, 0)
	}
	if len(keys) == 0 {
		empty := labelNew("Нет компьютеров")
		addClass(empty, "dim")
		legend.PackStart(empty, false, false, 0)
	}
	row.PackStart(legend, true, true, 0)
	body.PackStart(row, false, false, 0)
	return card
}

// drawGroupsDonut — draw-колбэк диаграммы групп: сектора по числу
// компьютеров в группе, цвета — groupColor() (hosts.go).
func (u *DashUI) drawGroupsDonut(ctx *cairo.Context, da *gtk.DrawingArea) {
	w := float64(da.GetAllocatedWidth())
	h := float64(da.GetAllocatedHeight())
	if w < 60 || h < 60 {
		return
	}
	p := currentPalette()
	counts := store.GroupCounts()
	if len(counts) == 0 {
		cairoSource(ctx, p.Faint)
		ctx.SetFontSize(11)
		cairoShowCentered(ctx, "Нет данных", w/2, h/2)
		return
	}
	parts := make([]DonutPart, 0, len(counts))
	for _, g := range dashGroupKeys(counts) {
		parts = append(parts, DonutPart{Label: g, Value: float64(counts[g]), Color: groupColor(g)})
	}
	r := math.Min(w, h)/2 - 8
	drawDonut(ctx, w/2, h/2, r, 0.55, parts)
}

// buildActionsCard — «Быстрые действия»: кнопки переходов по разделам.
func (u *DashUI) buildActionsCard() gtk.IWidget {
	card, body := u.widgetCard("Быстрые действия", "", nil)
	p := currentPalette()
	btns := boxNew(gtk.ORIENTATION_HORIZONTAL, 8)
	for _, it := range []struct{ id, icon, label string }{
		{"hosts", "server", "Список компьютеров"},
		{"monitor", "pulse", "Мониторинг"},
		{"playbook", "play", "Плейбуки"},
		{"panels", "globe", "Веб-панели"},
		{"tasks", "bolt", "Центр задач"},
		{"sftp", "folder", "Файлы"},
	} {
		btns.PackStart(dashNavButton(it.icon, it.label, it.id, p), false, false, 0)
	}
	body.PackStart(btns, false, false, 0)
	return card
}

// ---------- конфигурация виджетов ----------

// dashWidgetDef — нормализованный элемент конфигурации виджета.
type dashWidgetDef struct {
	id      string
	visible bool
}

// dashConfigList — нормализованный состав виджетов: порядок из
// Settings.DashWidgets (если задан); неизвестные id отбрасываются,
// дубликаты схлопываются, появившиеся после сохранения виджеты
// добавляются в конец видимыми. Пустой конфиг = порядок по умолчанию,
// все виджеты видимы.
func dashConfigList() []dashWidgetDef {
	ids := append([]string(nil), dashWidgetOrder...)
	vis := map[string]bool{}
	for _, id := range ids {
		vis[id] = true
	}
	cfg := append([]WidgetConfig(nil), store.State.Settings.DashWidgets...)
	if len(cfg) > 0 {
		sort.SliceStable(cfg, func(i, j int) bool { return cfg[i].Order < cfg[j].Order })
		seen := map[string]bool{}
		ordered := make([]string, 0, len(ids))
		for _, c := range cfg {
			if _, ok := vis[c.ID]; !ok || seen[c.ID] {
				continue
			}
			seen[c.ID] = true
			vis[c.ID] = c.Visible
			ordered = append(ordered, c.ID)
		}
		for _, id := range ids {
			if !seen[id] {
				ordered = append(ordered, id)
			}
		}
		ids = ordered
	}
	out := make([]dashWidgetDef, 0, len(ids))
	for _, id := range ids {
		out = append(out, dashWidgetDef{id: id, visible: vis[id]})
	}
	return out
}

// widgetsDialog — менеджер виджетов «Обзора»: для каждого виджета
// чекбокс «показывать» и кнопки ↑/↓ изменения порядка. По «Сохранить»
// конфиг пишется в Settings.DashWidgets (WidgetConfig) и страница
// пересобирается. Модальный диалог (паттерн schedui.go editDialogImpl).
func (u *DashUI) widgetsDialog() {
	d, err := gtk.DialogNewWithButtons(
		"Виджеты обзора", app.window, gtk.DIALOG_MODAL,
		[]interface{}{"Сохранить", gtk.RESPONSE_ACCEPT},
		[]interface{}{"Отмена", gtk.RESPONSE_CANCEL},
	)
	if err != nil || d == nil {
		return
	}
	defer d.Destroy()
	defer unregisterModal()
	registerModal(d)
	d.SetDefaultSize(420, 360)

	// локальная копия конфигурации — применяем только по «Сохранить»
	list := dashConfigList()
	ids := make([]string, 0, len(list))
	vis := map[string]bool{}
	for _, it := range list {
		ids = append(ids, it.id)
		vis[it.id] = it.visible
	}

	box, _ := d.GetContentArea()
	box.SetMarginStart(14)
	box.SetMarginEnd(14)
	box.SetMarginTop(10)
	box.SetMarginBottom(6)
	hint := labelNew("Галочка — показывать виджет на странице, стрелки — порядок сверху вниз")
	addClass(hint, "dim")
	hint.SetLineWrap(true)
	box.PackStart(hint, false, false, 6)

	rows := boxNew(gtk.ORIENTATION_VERTICAL, 4)
	box.PackStart(rows, true, true, 0)

	// moveRow меняет элементы местами и перекладывает строки заново;
	// чекбоксы пересоздаются с текущими значениями — видимость не теряется
	var redraw func()
	moveRow := func(from, to int) {
		if to < 0 || to >= len(ids) || from == to {
			return
		}
		ids[from], ids[to] = ids[to], ids[from]
		redraw()
	}
	redraw = func() {
		rows.GetChildren().Foreach(func(item interface{}) {
			if w, ok := item.(*gtk.Widget); ok {
				rows.Remove(w)
			}
		})
		for i, id := range ids {
			r := boxNew(gtk.ORIENTATION_HORIZONTAL, 6)
			cb, cerr := gtk.CheckButtonNewWithLabel(dashWidgetTitles[id])
			if cerr == nil {
				cb.SetActive(vis[id])
				cb.Connect("toggled", func() {
					vis[id] = cb.GetActive() // id копируется на каждой итерации (Go 1.22+)
				})
				r.PackStart(cb, true, true, 0)
			} else {
				r.PackStart(labelNew(dashWidgetTitles[id]), true, true, 0)
			}
			up := buttonNew("↑")
			addClass(up, "flat")
			up.SetSensitive(i > 0)
			up.SetTooltipText("Переместить выше")
			up.Connect("clicked", func() {
				for j, cur := range ids {
					if cur == id {
						moveRow(j, j-1)
						return
					}
				}
			})
			r.PackStart(up, false, false, 0)
			dn := buttonNew("↓")
			addClass(dn, "flat")
			dn.SetSensitive(i < len(ids)-1)
			dn.SetTooltipText("Переместить ниже")
			dn.Connect("clicked", func() {
				for j, cur := range ids {
					if cur == id {
						moveRow(j, j+1)
						return
					}
				}
			})
			r.PackStart(dn, false, false, 0)
			rows.PackStart(r, false, false, 0)
		}
		rows.ShowAll()
	}
	redraw()

	box.ShowAll()
	if d.Run() == gtk.RESPONSE_ACCEPT {
		cfg := make([]WidgetConfig, 0, len(ids))
		for i, id := range ids {
			cfg = append(cfg, WidgetConfig{ID: id, Visible: vis[id], Order: i})
		}
		store.State.Settings.DashWidgets = cfg
		_ = store.Save()
		u.rebuild()
	}
}

// hoverQuickRow — обёртка строки списка с мини-кнопками при наведении:
// терминал (>_), SFTP (папка), карточка компьютера (i). Кнопки собраны в
// правом верхнем углу строки (GtkOverlay) и показываются только пока
// курсор на строке (Блок 2 п.1 доработки).
func hoverQuickRow(inner gtk.IWidget, ip string) gtk.IWidget {
	ov, err := gtk.OverlayNew()
	if err != nil || ov == nil {
		return inner
	}
	ov.Add(inner)
	bar, _ := gtk.BoxNew(gtk.ORIENTATION_HORIZONTAL, 4)
	addClass(bar, "hoverbar")
	mkBtn := func(kind, tip string, fn func()) gtk.IWidget {
		b, _ := gtk.ButtonNew()
		b.SetTooltipText(tip)
		img, _ := gtk.ImageNew()
		setIcon(img, kind, currentPalette().Accent, 14)
		b.Add(img)
		addClass(b, "flat")
		b.Connect("clicked", fn)
		return b
	}
	bar.PackStart(mkBtn("terminal", "Терминал", func() {
		app.hostsUI.selectHostsByIP([]string{ip})
		app.activateNav("multiterm")
	}), false, false, 0)
	bar.PackStart(mkBtn("folder", "SFTP", func() {
		app.hostsUI.selectHostsByIP([]string{ip})
		app.activateNav("sftp")
	}), false, false, 0)
	bar.PackStart(mkBtn("info", "Карточка компьютера", func() {
		app.hostsUI.selectHostsByIP([]string{ip})
		if app.cardUI != nil {
			app.cardUI.showFor(ip)
		}
		app.activateNav("hostcard")
	}), false, false, 0)
	bar.SetHAlign(gtk.ALIGN_END)
	bar.SetVAlign(gtk.ALIGN_START)
	bar.SetMarginTop(2)
	bar.SetMarginEnd(4)
	bar.SetNoShowAll(true)
	ov.AddOverlay(bar)
	ev, _ := gtk.EventBoxNew()
	ev.Add(ov)
	ev.Connect("enter-notify-event", func() bool { bar.ShowAll(); return false })
	ev.Connect("leave-notify-event", func() bool { bar.Hide(); return false })
	return ev
}
