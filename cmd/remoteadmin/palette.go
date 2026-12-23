package main

// palette.go — глобальная палитра команд Ctrl+K (v1.25.0, Этап 2 ТЗ
// «Новый дизайн», компонент «Enterprise Desktop 2.0»).
//
// Открытие: Ctrl+K в главном окне (ui.go) либо клик по поисковой строке
// топбара (app.searchBtn). Палитра — безрамочное модальное окно по центру
// родителя с GtkSearchEntry и списком результатов GtkListBox:
//   • Разделы  — все navItems (app.activateNav);
//   • Хосты    — store.State.Hosts («Хосты» + selectHostsByIP, лимит 40);
//   • Шаблоны  — store.State.Templates («Библиотека» + selectByName, лимит 20);
//   • Действия — Настройки, О программе, Свернуть меню, Обновить метрики.
// Поиск — подстрока без учёта регистра по заголовку, подзаголовку и типу
// строки; пустой запрос показывает разделы и действия. Клавиатура: ↑/↓ —
// выбор с закольцовыванием, Enter — активировать выбранное (по умолчанию
// первое), Esc — закрыть. Окно создаётся один раз: повторный Ctrl+K
// поднимает существующее окно и возвращает фокус в строку поиска.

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

// paletteOpen — открытое окно палитры; защищает от повторного открытия.
var paletteOpen *gtk.Window

// Ограничения индекса (ТЗ Этап 2): не показывать сотни строк в одном списке.
const (
	paletteHostsLimit = 40
	paletteTplLimit   = 20
)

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
	vb.PackStart(t, false, false, 0)

	s := labelNew("")
	addClass(s, "palkind")
	s.SetMarkup(`<span size="8700" foreground="` + currentPalette().Dim + `">` +
		escapeMarkup(c.sub) + `</span>`)
	s.SetHAlign(gtk.ALIGN_START)
	vb.PackStart(s, false, false, 0)

	h.PackStart(vb, true, false, 0)
	row.Add(h)
	return row
}

// openCommandPalette — модальное безрамочное окно палитры команд (Ctrl+K).
func openCommandPalette() {
	if app == nil || app.window == nil {
		return
	}
	// уже открыта — поднять окно и вернуть фокус (двойное окно запрещено)
	if paletteOpen != nil {
		paletteOpen.Present()
		return
	}

	win, err := gtk.WindowNew(gtk.WINDOW_TOPLEVEL)
	if err != nil || win == nil {
		return
	}
	win.SetDecorated(false)
	win.SetModal(true)
	win.SetTransientFor(app.window)
	win.SetPosition(gtk.WIN_POS_CENTER_ON_PARENT)
	win.SetDefaultSize(560, 470)
	win.SetTypeHint(gdk.WINDOW_TYPE_HINT_DIALOG)

	root := boxNew(gtk.ORIENTATION_VERTICAL, 0)
	addClass(root, "rapalette")

	// строка поиска сверху (стиль крупного поля задаёт .rapalette entry)
	entry, serr := gtk.SearchEntryNew()
	if serr != nil || entry == nil {
		win.Destroy()
		return
	}
	entry.SetPlaceholderText("Поиск: раздел, хост, шаблон...")
	root.PackStart(entry, false, false, 6)

	// список результатов (GtkListBox есть в vendored gotk3 — TreeView не нужен)
	scroll, scerr := gtk.ScrolledWindowNew(nil, nil)
	if scerr != nil || scroll == nil {
		win.Destroy()
		return
	}
	scroll.SetPolicy(gtk.POLICY_NEVER, gtk.POLICY_AUTOMATIC)
	root.PackStart(scroll, true, true, 2)

	lb, lerr := gtk.ListBoxNew()
	if lerr != nil || lb == nil {
		win.Destroy()
		return
	}
	lb.SetSelectionMode(gtk.SELECTION_BROWSE)
	lb.SetActivateOnSingleClick(true)
	scroll.Add(lb)

	// подсказка по клавиатуре внизу окна
	hint := labelNew("↑↓ — навигация   ·   Enter — открыть   ·   Esc — закрыть")
	addClass(hint, "palkind")
	hint.SetHAlign(gtk.ALIGN_START)
	root.PackStart(hint, false, false, 2)

	cmds := buildPaletteIndex()
	var rows []*gtk.ListBoxRow // видимые строки (в порядке списка)
	var cur []paletteCmd       // команды, соответствующие строкам
	sel := 0

	// selClasses — подсветка выбранной строки классом .palrow-selected
	selClasses := func(idx int) {
		for i, r := range rows {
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
	// до 40): координата берётся из allocation строки относительно списка,
	// page size корректирует нижнюю границу видимой области.
	scrollToSel := func(idx int) {
		if idx < 0 || idx >= len(rows) || rows[idx] == nil {
			return
		}
		al := rows[idx].ToWidget().GetAllocation()
		if al == nil {
			return
		}
		_, y, _, h := al.GetRectangleInt()
		va := scroll.GetVAdjustment()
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

	// setSel — выбрать строку idx с закольцовыванием
	setSel := func(idx int) {
		if len(rows) == 0 {
			sel = 0
			return
		}
		if idx < 0 {
			idx = 0
		}
		if idx >= len(rows) {
			idx = len(rows) - 1
		}
		sel = idx
		lb.SelectRow(rows[idx])
		selClasses(idx)
		scrollToSel(idx)
	}

	// rebuild — пересборка списка результатов по текущему запросу
	rebuild := func() {
		for _, r := range rows {
			if r != nil {
				lb.Remove(r)
			}
		}
		rows = rows[:0]
		cur = cur[:0]
		q := ""
		if t, terr := entry.GetText(); terr == nil {
			q = t
		}
		for _, c := range cmds {
			if !paletteFilter(c, q) {
				continue
			}
			r := makePaletteRow(c)
			if r == nil {
				continue
			}
			lb.Add(r)
			rows = append(rows, r)
			cur = append(cur, c)
		}
		sel = 0
		if len(rows) > 0 {
			lb.SelectRow(rows[0])
			selClasses(0)
		}
	}

	// activate — выполнить выбранную (или первую) команду и закрыть окно
	activate := func(idx int) {
		if len(cur) == 0 {
			return
		}
		if idx < 0 || idx >= len(cur) {
			idx = 0 // ничего не выбрано — активировать первый результат
		}
		c := cur[idx]
		win.Destroy() // палитра закрывается до активации команды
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
	entry.Connect("changed", func() { rebuild() })

	// клик мышью: одиночный клик активирует (SetActivateOnSingleClick),
	// выбор через row-selected синхронизирует классы подсветки
	lb.Connect("row-selected", func() {
		r := lb.GetSelectedRow()
		if r == nil {
			return
		}
		idx := r.GetIndex()
		if idx >= 0 && idx < len(rows) {
			sel = idx
			selClasses(idx)
		}
	})
	lb.Connect("row-activated", func() { activate(sel) })

	// клавиатура: единый обработчик для строки поиска и окна (фокус может
	// остаться на любой части палитры)
	keyHandle := func(ev *gdk.Event) bool {
		ke := gdk.EventKeyNewFromEvent(ev)
		if ke == nil {
			return false
		}
		switch ke.KeyVal() {
		case gdk.KEY_Escape:
			win.Destroy()
			return true
		case gdk.KEY_Up:
			if len(rows) > 0 {
				setSel((sel - 1 + len(rows)) % len(rows))
			}
			return true
		case gdk.KEY_Down:
			if len(rows) > 0 {
				setSel((sel + 1) % len(rows))
			}
			return true
		case gdk.KEY_Return, gdk.KEY_ISO_Enter, gdk.KEY_KP_Enter:
			// v1.26.0 (доработка Б2.3): Ctrl+Enter на хосте — сразу терминал
			// («набрать имя хоста и сразу открыть по нему терминал»)
			if sel >= 0 && sel < len(cur) && cur[sel].ip != "" &&
				ke.State()&uint(gdk.CONTROL_MASK) != 0 && app != nil && app.hostsUI != nil {
				win.Destroy()
				app.hostsUI.selectHostsByIP([]string{cur[sel].ip})
				app.activateNav("multiterm")
				return true
			}
			activate(sel)
			return true
		}
		return false
	}
	entry.Connect("key-press-event", func(_ *gtk.SearchEntry, ev *gdk.Event) bool {
		return keyHandle(ev)
	})
	win.Connect("key-press-event", func(_ *gtk.Window, ev *gdk.Event) bool {
		return keyHandle(ev)
	})

	// destroy — обнулить ссылку, чтобы палитру можно было открыть снова
	win.Connect("destroy", func() { paletteOpen = nil })

	rebuild()
	win.ShowAll()
	paletteOpen = win
	// фокус в строку поиска после отрисовки
	glibIdle(func() { entry.GrabFocus() })
}
