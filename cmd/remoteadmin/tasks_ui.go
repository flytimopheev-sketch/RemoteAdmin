package main

// tasks_ui.go — страница «Центр задач» (v1.25.0, Этап 7 ТЗ «Новый дизайн»,
// макет remoteadmin3.html): активный запуск с живым прогрессом и история
// запусков с матрицей результатов «хост × шаг».
//
// Источники данных:
//   • активный запуск — curSession (runner.go): тот же указатель, которым
//     пользуется панель «Выполнение» (execpanel.stopClicked); сессия
//     читается только через потокобезопасные методы RunSession —
//     counts/hostsDone/toRecord сами берут s.mu;
//   • история — loadRunHistory() (~/.config/RemoteAdmin/runs/*.json,
//     объём маленький, чтение выполняется в main-потоке при refresh).
//
// Все GTK-вызовы — из main-потока: refresh() оборачивает пересборку в
// glibIdle, живые числа/прогресс обновляет тикер glibTimeout(1500 мс),
// который работает только пока открыта вкладка «tasks».

import (
	"fmt"
	"strings"
	"time"

	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"
)

// Константы страницы (v1.25.0).
const (
	tasksHistoryMax  = 15   // записей истории на странице
	tasksTickerMs    = 1500 // период тикера живого обновления (мс)
	matrixStepsMax   = 12   // максимум колонок шагов в матрице результатов
	matrixTitleRunes = 14   // длина заголовка шага в шапке матрицы
)

// TasksUI — страница «Центр задач».
type TasksUI struct {
	widget gtk.IWidget

	// активный запуск (карточка видна, только пока есть curSession)
	actCard  *gtk.Box
	actTitle *gtk.Label
	actDim   *gtk.Label
	actBadge *gtk.Label
	actPb    *gtk.ProgressBar
	actStats *gtk.Label
	actStop  *gtk.Button

	// история запусков
	histList  *gtk.Box   // строки истории (перестраиваются в refresh)
	histEmpty *gtk.Label // пустое состояние

	cur *RunSession // сессия, показанная в активной карточке
}

// newTasksUI строит страницу: шапка .rapagehead, карточка активного запуска
// и карточка «История запусков». Тикер живого обновления запускается здесь
// один раз.
func newTasksUI() *TasksUI {
	u := &TasksUI{}

	page := boxNew(gtk.ORIENTATION_VERTICAL, 12)

	// ---------- шапка .rapagehead ----------
	head := boxNew(gtk.ORIENTATION_HORIZONTAL, 10)
	addClass(head, "rapagehead")
	headTitles := boxNew(gtk.ORIENTATION_VERTICAL, 2)
	big := labelNew("Центр задач")
	addClass(big, "big")
	big.SetXAlign(0)
	headTitles.PackStart(big, false, false, 0)
	dim := labelNew("Активные операции и история выполнения")
	addClass(dim, "dim")
	dim.SetXAlign(0)
	headTitles.PackStart(dim, false, false, 0)
	head.PackStart(headTitles, true, true, 0)
	btnJournal := buttonNew("Журнал →")
	addClass(btnJournal, "flat")
	btnJournal.SetTooltipText("Открыть вкладку «Журнал»: события приложения и сохранённые запуски")
	btnJournal.Connect("clicked", func() {
		if app != nil {
			app.activateNav("reports")
		}
	})
	head.PackEnd(btnJournal, false, false, 0)
	page.PackStart(head, false, false, 0)

	// ---------- карточка активного запуска ----------
	u.buildActiveCard()
	page.PackStart(u.actCard, false, false, 0)

	// ---------- карточка истории ----------
	histCard := NewCard()
	histCard.PackStart(NewCardTitle("История запусков"), false, false, 0)
	histSep, _ := gtk.SeparatorNew(gtk.ORIENTATION_HORIZONTAL)
	histCard.PackStart(histSep, false, false, 0)
	u.histList = boxNew(gtk.ORIENTATION_VERTICAL, 6)
	histCard.PackStart(u.histList, false, false, 0)
	u.histEmpty = labelNew("Запусков пока не было — начните с вкладки «Хосты» или «Плейбуки»")
	addClass(u.histEmpty, "raempty")
	u.histEmpty.SetXAlign(0)
	histCard.PackStart(u.histEmpty, false, false, 0)
	page.PackStart(histCard, false, false, 0)

	sc := scrolled(page, 0)
	sc.SetVExpand(true)
	u.widget = sc

	// первое заполнение — синхронно до win.ShowAll(), чтобы видимость
	// карточек сразу была корректной; дальше обновляют refresh/тикер
	u.rebuild()

	// v1.25.0: тикер живого обновления. Пока открыта вкладка «Центр задач»:
	// смена активной сессии (начало/завершение запуска) — полная пересборка,
	// иначе — только числа и прогресс активной карточки.
	glibTimeout(tasksTickerMs, func() bool {
		if app == nil || app.active != "tasks" || app.tasksUI == nil {
			return true // продолжать: страница ещё не открыта
		}
		s := curSession.Load()
		if s != u.cur {
			u.refresh()
			return true
		}
		if s != nil {
			u.updateActiveCard(s)
		}
		return true // продолжать
	})
	return u
}

// buildActiveCard — статическая структура карточки активного запуска
// (заполняется в updateActiveCard, показывается только при наличии сессии).
func (u *TasksUI) buildActiveCard() {
	u.actCard = NewCard()
	u.actCard.SetNoShowAll(true) // видимость управляет updateActiveCard

	headRow := boxNew(gtk.ORIENTATION_HORIZONTAL, 10)
	titles := boxNew(gtk.ORIENTATION_VERTICAL, 1)
	u.actTitle = labelNew("")
	u.actTitle.SetXAlign(0)
	titles.PackStart(u.actTitle, false, false, 0)
	u.actDim = labelNew("")
	addClass(u.actDim, "rahint")
	u.actDim.SetXAlign(0)
	titles.PackStart(u.actDim, false, false, 0)
	headRow.PackStart(titles, false, false, 0)
	u.actBadge = NewBadge("Выполняется", "blue")
	headRow.PackEnd(u.actBadge, false, false, 0)
	u.actCard.PackStart(headRow, false, false, 0)

	u.actPb, _ = gtk.ProgressBarNew()
	u.actPb.SetShowText(true)
	u.actPb.SetText("")
	u.actCard.PackStart(u.actPb, false, false, 0)

	bottom := boxNew(gtk.ORIENTATION_HORIZONTAL, 8)
	u.actStats = labelNew("")
	addClass(u.actStats, "rahint")
	u.actStats.SetXAlign(0)
	bottom.PackStart(u.actStats, false, false, 0)
	sp := boxNew(gtk.ORIENTATION_HORIZONTAL, 0)
	bottom.PackStart(sp, true, true, 0)
	btnMore := buttonNew("Подробнее")
	addClass(btnMore, "flat")
	btnMore.SetTooltipText("Матрица результатов «хост × шаг» текущего запуска")
	btnMore.Connect("clicked", func() {
		// toRecord сам берёт s.mu — снимок результатов потокобезопасен
		if s := u.cur; s != nil {
			showMatrixDialog(s.toRecord())
		}
	})
	bottom.PackEnd(btnMore, false, false, 0)
	u.actStop = buttonNew("Остановить")
	addClass(u.actStop, "danger")
	u.actStop.SetTooltipText("Прервать текущие команды и не запускать новые шаги")
	u.actStop.Connect("clicked", func() { u.stopActive() })
	bottom.PackEnd(u.actStop, false, false, 0)
	u.actCard.PackStart(bottom, false, false, 0)
}

// stopActive — «Остановить» в активной карточке: подтверждение и полный
// останов через публичный метод RunSession.stopBoth (runner.go).
func (u *TasksUI) stopActive() {
	s := u.cur
	if s == nil || !s.Finished.IsZero() {
		return
	}
	if !confirmDangerAction(app.window, "Остановить запуск",
		fmt.Sprintf("Прервать запуск «%s»?\n\nВыполняющиеся команды будут остановлены, остальные шаги не запустятся.", s.Label),
		"Остановить") {
		return
	}
	s.stopBoth()
	logf("warn", "⏹ Остановка запуска «%s» из «Центра задач»", s.Label)
}

// updateActiveCard — числа/прогресс активной карточки (вызывается из
// rebuild и из тикера; работает только в main-потоке).
func (u *TasksUI) updateActiveCard(s *RunSession) {
	if s == nil {
		u.actCard.SetVisible(false)
		return
	}
	u.actTitle.SetMarkup("<b>" + escapeMarkup(s.Label) + "</b>")
	dim := fmt.Sprintf("Старт %s · хостов: %d", s.Started.Format("02.01.2006 15:04"), len(s.Hosts))
	if !s.Finished.IsZero() {
		dim += fmt.Sprintf(" · завершён %s", s.Finished.Format("15:04"))
	} else {
		dim += fmt.Sprintf(" · идёт %s", formatDur(time.Since(s.Started).Milliseconds()))
	}
	u.actDim.SetText(dim)

	done, total := s.hostsDone()
	u.actPb.SetFraction(clamp01(tasksFrac(done, total)))
	u.actPb.SetText(fmt.Sprintf("%d/%d", done, total))

	okN, failN, cancelN, _ := s.counts()
	u.actStats.SetText(fmt.Sprintf("OK: %d · Ошибки: %d · Отменено: %d", okN, failN, cancelN))
	u.actStop.SetSensitive(s.Finished.IsZero())
	u.actCard.SetVisible(true)
}

// refresh — пересборка страницы (вызывается из ui.go при открытии вкладки,
// из тикера при смене сессии и после refreshAfterUnlock). Сама работа идёт
// в glibIdle, т.е. в main-потоке.
func (u *TasksUI) refresh() {
	if u == nil || u.widget == nil {
		return
	}
	glibIdle(func() { u.rebuild() })
}

// rebuild — актуализирует активную карточку и список истории.
func (u *TasksUI) rebuild() {
	s := curSession.Load()
	u.cur = s
	u.updateActiveCard(s)

	tasksClearBox(u.histList)
	recs := loadRunHistory()
	u.histEmpty.SetVisible(len(recs) == 0)
	n := len(recs)
	if n > tasksHistoryMax {
		n = tasksHistoryMax
	}
	for _, rec := range recs[:n] {
		u.histList.PackStart(u.historyRow(rec), false, false, 0)
	}
	u.histList.ShowAll()
}

// historyRow — строка истории: значок, название и дата, итоговый бейдж,
// тонкий прогресс «успешно/всего», кнопка «Подробнее» (матрица результатов).
func (u *TasksUI) historyRow(rec RunRecord) *gtk.Box {
	p := currentPalette()
	row := boxNew(gtk.ORIENTATION_HORIZONTAL, 10)

	img, _ := gtk.ImageNew()
	setIcon(img, "doc", p.Dim, 18)
	row.PackStart(img, false, false, 0)

	titles := boxNew(gtk.ORIENTATION_VERTICAL, 1)
	lbl := rec.Label
	if lbl == "" {
		lbl = rec.ID
	}
	l1 := labelNew("")
	l1.SetMarkup("<b>" + escapeMarkup(lbl) + "</b>")
	l1.SetXAlign(0)
	titles.PackStart(l1, false, false, 0)
	l2 := labelNew(fmt.Sprintf("%s · хостов: %d", rec.Started.Format("02.01.2006 15:04"), len(rec.Hosts)))
	addClass(l2, "rahint")
	l2.SetXAlign(0)
	titles.PackStart(l2, false, false, 0)
	row.PackStart(titles, false, false, 0)

	sp := boxNew(gtk.ORIENTATION_HORIZONTAL, 0)
	row.PackStart(sp, true, true, 0)

	okN, failN, cancelN, _ := countsOf(rec.Results)
	total := len(rec.Results)

	// итог запуска бейджем: ошибки → красный, отмены → жёлтый, иначе зелёный
	var badge *gtk.Label
	switch {
	case failN > 0:
		badge = NewBadge(fmt.Sprintf("Ошибки: %d", failN), "red")
	case cancelN > 0:
		badge = NewBadge("Отменено", "yellow")
	default:
		badge = NewBadge("Успешно", "green")
	}
	row.PackStart(badge, false, false, 0)

	pb, _ := gtk.ProgressBarNew()
	pb.SetShowText(false)
	pb.SetFraction(clamp01(tasksFrac(okN, total)))
	pb.SetSizeRequest(110, -1)
	switch {
	case failN > 0:
		addClass(pb, "pb-danger")
	case cancelN > 0:
		addClass(pb, "pb-warn")
	default:
		addClass(pb, "pb-ok")
	}
	row.PackStart(pb, false, false, 0)

	btn := buttonNew("Подробнее")
	addClass(btn, "flat")
	btn.SetTooltipText("Матрица результатов «хост × шаг»")
	recCopy := rec // копия для замыкания
	btn.Connect("clicked", func() { showMatrixDialog(recCopy) })
	row.PackEnd(btn, false, false, 0)
	return row
}

// ---------------------------------------------------------------------------
// Матрица результатов «хост × шаг» (v1.25.0, Этап 7 ТЗ «Новый дизайн»)
// ---------------------------------------------------------------------------

// showMatrixDialog — модальное окно с матрицей результатов запуска.
// Колонки: «Хост» + шаги (заголовки обрезаются, полный текст — в подсказке);
// максимум matrixStepsMax колонок шагов, дальше «+N ещё». Двойной щелчок
// по ячейке открывает вывод задачи для пары «хост—шаг».
func showMatrixDialog(rec RunRecord) {
	if app == nil || app.window == nil {
		return
	}
	title := "Матрица результатов — " + rec.Label
	d, err := gtk.DialogNewWithButtons(title, app.window, gtk.DIALOG_MODAL,
		[]interface{}{"Закрыть", gtk.RESPONSE_CLOSE})
	if err != nil || d == nil {
		return
	}
	defer d.Destroy()
	defer unregisterModal()
	registerModal(d)
	d.SetDefaultSize(820, 560)
	box, _ := d.GetContentArea()
	box.SetMarginStart(12)
	box.SetMarginEnd(12)
	box.SetMarginTop(10)
	box.SetMarginBottom(8)

	steps := rec.Tasks
	if len(steps) > matrixStepsMax {
		steps = steps[:matrixStepsMax]
	}
	extra := len(rec.Tasks) - len(steps)

	// колонки: «Хост» (текст) + шаги (markup-ячейки). Заголовки шагов
	// уникальны — по ним колонка узнаётся в row-activated.
	titles := []string{"Хост"}
	types := []glib.Type{glib.TYPE_STRING}
	markup := map[int]bool{}
	titleIdx := map[string]int{}
	seen := map[string]int{}
	for i, t := range steps {
		ft := t.StepTitle()
		if ft == "" {
			ft = fmt.Sprintf("Шаг %d", i+1)
		}
		base := ft
		if n := seen[base]; n > 0 {
			ft = fmt.Sprintf("%s ·%d", base, n+1) // дубликат после обрезки — суффикс
		}
		seen[base]++
		titles = append(titles, ft)
		types = append(types, glib.TYPE_STRING)
		markup[len(titles)-1] = true
		titleIdx[ft] = i
	}
	if extra > 0 {
		titles = append(titles, fmt.Sprintf("+%d ещё", extra))
		types = append(types, glib.TYPE_STRING)
		markup[len(titles)-1] = true
	}

	tv, st := makeTreeM(titles, types, markup)
	if tv == nil || st == nil {
		return
	}
	if sel, err := tv.GetSelection(); err == nil && sel != nil {
		sel.SetMode(gtk.SELECTION_SINGLE)
	}

	// шапки шагов: обрезанный текст + полный заголовок в подсказке
	for i := range steps {
		col := tv.GetColumn(i + 1)
		if col == nil {
			continue
		}
		full := steps[i].StepTitle()
		if full == "" {
			full = fmt.Sprintf("Шаг %d", i+1)
		}
		hd := labelNew(tasksStepShort(full, matrixTitleRunes))
		hd.SetTooltipText(full)
		hd.ShowAll()
		col.SetWidget(hd)
	}

	// результаты: map[хост]map[индекс шага]TaskResult (последняя попытка)
	cells := map[string]map[int]TaskResult{}
	for _, r := range rec.Results {
		m := cells[r.Host]
		if m == nil {
			m = map[int]TaskResult{}
			cells[r.Host] = m
		}
		if old, ok := m[r.TaskIdx]; !ok || r.Start.After(old.Start) {
			m[r.TaskIdx] = r
		}
	}

	p := currentPalette()
	for _, h := range rec.Hosts {
		iter := st.Append()
		_ = st.SetValue(iter, 0, h) // колонка «Хост» — без markup
		m := cells[h]
		for i := range steps {
			_ = st.SetValue(iter, i+1, tasksCellMarkup(m[i+1], p))
		}
		if extra > 0 {
			_ = st.SetValue(iter, len(steps)+1,
				fmt.Sprintf(`<span foreground="%s">…</span>`, p.Faint))
		}
	}

	// двойной щелчок по ячейке — вывод пары «хост—шаг»
	tv.Connect("row-activated", func(_ *gtk.TreeView, path *gtk.TreePath, col *gtk.TreeViewColumn) {
		if path == nil || col == nil {
			return
		}
		rowIdx := 0
		if ind := path.GetIndices(); len(ind) > 0 {
			rowIdx = ind[0]
		}
		if rowIdx < 0 || rowIdx >= len(rec.Hosts) {
			return
		}
		idx, ok := titleIdx[col.GetTitle()]
		if !ok {
			return // колонка «Хост» или «+N ещё»
		}
		showMatrixPairOutput(rec, rec.Hosts[rowIdx], idx)
	})

	sc := scrolled(tv, 0)
	sc.SetVExpand(true)
	box.PackStart(sc, true, true, 0)

	hint := labelNew("Двойной щелчок по ячейке — вывод задачи на хосте (stdout/stderr).")
	addClass(hint, "rahint")
	hint.SetXAlign(0)
	box.PackStart(hint, false, false, 3)

	legend := labelNew("")
	legend.SetMarkup(fmt.Sprintf(
		`<span foreground="%s">✓</span> успешно · <span foreground="%s">✕</span> ошибка · <span foreground="%s">✕!</span> отменено · <span foreground="%s">◷</span> выполняется · <span foreground="%s">—</span> пропущено / нет данных`,
		p.Ok, p.Danger, p.Faint, p.Accent, p.Faint))
	legend.SetXAlign(0)
	box.PackStart(legend, false, false, 2)
	box.ShowAll()
	d.Run()
}

// tasksCellMarkup — символ и цвет ячейки матрицы по статусу TaskResult.
// Значения статусов — строковые константы runner.go (StSuccess/StError/
// StRunning/StQueued/StCancelled/StSkipped); прочее и пустое — «—» приглушённо.
func tasksCellMarkup(r TaskResult, p palette) string {
	sym, color := "—", p.Faint
	switch r.Status {
	case StSuccess:
		sym, color = "✓", p.Ok
	case StError:
		sym, color = "✕", p.Danger
	case StRunning, StQueued:
		sym, color = "◷", p.Accent
	case StCancelled:
		sym, color = "✕!", p.Faint
	case StSkipped:
		sym, color = "—", p.Faint
	}
	return fmt.Sprintf(`<span foreground="%s">%s</span>`, color, sym)
}

// showMatrixPairOutput — окно вывода задачи (stdout/stderr) для пары
// «хост—шаг». viewer.go содержит только просмотрщики картинок/PDF, поэтому
// используется готовый текстовый диалог textViewDialog (dialogs.go):
// моноширинный TextView в ScrolledWindow, кнопка «Закрыть».
func showMatrixPairOutput(rec RunRecord, host string, idx int) {
	var res TaskResult
	for _, r := range rec.Results {
		if r.Host != host || r.TaskIdx != idx {
			continue
		}
		if res.Host == "" || r.Start.After(res.Start) {
			res = r
		}
	}
	step := ""
	if idx >= 0 && idx < len(rec.Tasks) {
		step = rec.Tasks[idx].StepTitle()
	}
	if step == "" {
		step = res.TaskName
	}
	if res.Host == "" {
		textViewDialog(app.window, host+" — "+step,
			"Нет данных: задача не выполнялась на этом хосте (шаг пропущен или запуск прерван раньше).", false)
		return
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Статус: %s · код: %s · длительность: %s · попыток: %d\n",
		res.Status, rcText(res), formatDur(res.DurMs), res.Attempt)
	if res.Err != "" {
		b.WriteString("Ошибка: " + res.Err + "\n")
	}
	b.WriteString("\nSTDOUT\n" + orDash(res.Stdout))
	b.WriteString("\n\nSTDERR\n" + orDash(res.Stderr))
	textViewDialog(app.window, host+" — "+step, b.String(), false)
}

// ---------------------------------------------------------------------------
// мелкие утилиты страницы (имена с префиксом tasks* — без коллизий в пакете)
// ---------------------------------------------------------------------------

// tasksClearBox — удалить всех детей Box (паттерн webpanels.go: GetChildren).
func tasksClearBox(b *gtk.Box) {
	if b == nil {
		return
	}
	if ch := b.GetChildren(); ch != nil {
		ch.Foreach(func(item interface{}) {
			if w, ok := item.(*gtk.Widget); ok {
				b.Remove(w)
			}
		})
	}
}

// tasksStepShort — rune-safe обрезка заголовка шага с «…» (truncStr из
// playbook.go режет по байтам и ломает кириллицу).
func tasksStepShort(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// fracInt — деление для долей прогресса (0, если знаменатель пуст).
func tasksFrac(a, b int) float64 {
	if b <= 0 {
		return 0
	}
	return float64(a) / float64(b)
}
