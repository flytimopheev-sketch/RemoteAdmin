package main

// compare.go — сравнение отмеченных хостов (v1.25.0 «Enterprise Desktop 2.0»).
//
// showCompareDialog() вызывается с плавающей панели выделения списка хостов
// (hosts.go, кнопка «Сравнить»). Сравниваются параметры из state.json и
// кэша монитора (hostMetricPct — без SSH). Значения, отличающиеся от
// ПЕРВОГО выбранного хоста, подсвечиваются цветом Warn текущей палитры
// (в light-теме тоже читается). Максимум 6 хостов за раз.

import (
	"fmt"
	"strings"

	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"
)

// compareMaxHosts — сколько хостов можно сравнить за раз.
const compareMaxHosts = 6

// showCompareDialog — диалог «Сравнение компьютеров»: таблица
// «Параметр × хост» с подсветкой отличий.
func showCompareDialog() {
	if app == nil || app.hostsUI == nil {
		return
	}
	ips := app.hostsUI.selectedHosts()
	if len(ips) < 2 {
		infoDialog(app.window, "Выберите минимум два компьютера в списке хостов\n"+
			"(чекбокс или Ctrl/Shift + клик), затем нажмите «Сравнить».")
		return
	}
	if len(ips) > compareMaxHosts {
		logf("info", "⚖ Сравнение: показаны первые %d хост(ов) из %d", compareMaxHosts, len(ips))
		ips = ips[:compareMaxHosts]
	}

	// Метрики читаются ДО построения модели — в главном потоке (кэш
	// монитора читается под мьютексом; чтение короткое).
	type hostMetrics struct{ cpu, ram, disk float64 }
	met := map[string]hostMetrics{}
	haveMet := map[string]bool{}
	for _, ip := range ips {
		if c, r, d, ok := hostMetricPct(ip); ok {
			met[ip] = hostMetrics{c, r, d}
			haveMet[ip] = true
		}
	}

	hosts := make([]*HostEntry, len(ips))
	for i, ip := range ips {
		hosts[i] = store.FindHost(ip)
	}

	// заголовки: «Параметр» + имена хостов
	titles := []string{"Параметр"}
	for i, h := range hosts {
		if h != nil {
			titles = append(titles, h.DisplayName())
		} else {
			titles = append(titles, ips[i])
		}
	}
	n := len(ips)
	types := make([]glib.Type, n+1)
	for i := range types {
		types[i] = glib.TYPE_STRING
	}
	// все колонки значений — Pango-markup (подсветка отличий)
	markup := map[int]bool{}
	for i := 1; i <= n; i++ {
		markup[i] = true
	}
	tv, st := makeTreeM(titles, types, markup)
	if tv == nil || st == nil {
		return
	}

	p := currentPalette()

	// addRow — строка-параметр: name + значение по каждому хосту.
	// Значение, отличающееся от первого выбранного хоста, подсвечивается
	// цветом Warn палитры (markup-колонки).
	addRow := func(name string, vals []string) {
		for len(vals) < n {
			vals = append(vals, "—")
		}
		cols := make([]int, n+1)
		row := make([]interface{}, n+1)
		for i := 0; i <= n; i++ {
			cols[i] = i
		}
		row[0] = name
		for i := 0; i < n; i++ {
			v := vals[i]
			if v == "" {
				v = "—"
			}
			if i > 0 && v != vals[0] {
				row[i+1] = fmt.Sprintf("<span foreground=\"%s\">%s</span>", p.Warn, xmlEscapeStr(v))
			} else {
				row[i+1] = xmlEscapeStr(v)
			}
		}
		iter := st.Append()
		_ = st.Set(iter, cols, row)
	}

	rowOf := func(get func(h *HostEntry, ip string) string) []string {
		vals := make([]string, n)
		for i, ip := range ips {
			vals[i] = get(hosts[i], ip)
		}
		return vals
	}

	addRow("Группа", rowOf(func(h *HostEntry, _ string) string {
		if h == nil || h.Group == "" {
			return "—"
		}
		return h.Group
	}))
	addRow("Статус", rowOf(func(h *HostEntry, _ string) string {
		if h == nil {
			return "—"
		}
		return statusWord(h.Status)
	}))
	addRow("Среда", rowOf(func(h *HostEntry, _ string) string {
		if h == nil || h.Env == "" {
			return "—"
		}
		return h.Env
	}))
	addRow("Избранное", rowOf(func(h *HostEntry, _ string) string {
		if h == nil {
			return "—"
		}
		if h.Fav {
			return "да"
		}
		return "нет"
	}))
	addRow("CPU %", rowOf(func(_ *HostEntry, ip string) string {
		if !haveMet[ip] {
			return "—"
		}
		return fmt.Sprintf("%.0f%%", met[ip].cpu)
	}))
	addRow("RAM %", rowOf(func(_ *HostEntry, ip string) string {
		if !haveMet[ip] {
			return "—"
		}
		return fmt.Sprintf("%.0f%%", met[ip].ram)
	}))
	addRow("Диск %", rowOf(func(_ *HostEntry, ip string) string {
		if !haveMet[ip] {
			return "—"
		}
		return fmt.Sprintf("%.0f%%", met[ip].disk)
	}))
	addRow("Заметки", rowOf(func(h *HostEntry, _ string) string {
		if h == nil {
			return "—"
		}
		first := strings.SplitN(strings.TrimSpace(h.Notes), "\n", 2)[0]
		if first == "" {
			return "—"
		}
		return first
	}))

	// диалог по паттерну dialogs.go
	d, err := gtk.DialogNewWithButtons("Сравнение компьютеров", app.window, gtk.DIALOG_MODAL,
		[]interface{}{"Закрыть", gtk.RESPONSE_CLOSE},
	)
	if err != nil || d == nil {
		return
	}
	defer d.Destroy()
	registerModal(d)
	d.SetDefaultSize(760, 460)
	box, _ := d.GetContentArea()
	box.SetMarginStart(10)
	box.SetMarginEnd(10)
	box.SetMarginTop(8)
	box.SetMarginBottom(6)

	hint := labelNew("Жёлтым выделены значения, отличающиеся от первого выбранного компьютера. «—» — данных пока нет (запустите Мониторинг).")
	addClass(hint, "ramuted")
	hint.SetXAlign(0)
	hint.SetLineWrap(true)
	box.PackStart(hint, false, false, 4)

	sel, _ := tv.GetSelection()
	sel.SetMode(gtk.SELECTION_SINGLE)
	sc := scrolled(tv, 0)
	sc.SetVExpand(true)
	box.PackStart(sc, true, true, 4)

	// v1.26.0 (Этап 6): текстовый diff файла конфигурации между двумя
	// хостами (по SSH; построчная разметка в gtk.TextView)
	btnDiff, _ := gtk.ButtonNewWithLabel("Сравнить файл конфигурации…")
	btnDiff.SetTooltipText("Построчное сравнение одного файла на двух хостах (cat через SSH, цветной diff)")
	btnDiff.Connect("clicked", func() {
		d.Destroy()
		showFileDiffDialog(ips[0], "")
	})
	box.PackStart(btnDiff, false, false, 4)
	box.ShowAll()
	d.Run()
}
