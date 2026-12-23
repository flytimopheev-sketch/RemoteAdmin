package main

// diff_ui.go — текстовый Diff-просмотрщик для файлов конфигурации
// (Этап 6 ТЗ «Новый дизайн», п. 2): построчное сравнение содержимого
// одного файла на двух хостах с цветовой разметкой в gtk.TextView.
// Файлы читаются через SSH (cat), diff — LCS из diff.go.

import (
	"fmt"
	"os"
	"strings"

	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"
)

// showFileDiffDialog — диалог «Сравнить файл на двух хостах».
// preA/preB — предвыбранные хосты (могут быть пустыми).
func showFileDiffDialog(preA, preB string) {
	hosts := store.State.Hosts
	if len(hosts) < 2 {
		warnDialog(app.window, "Для сравнения файла нужно минимум два хоста в списке")
		return
	}
	d, err := gtk.DialogNewWithButtons(
		"Сравнить файл конфигурации", app.window, gtk.DIALOG_MODAL,
		[]interface{}{"Закрыть", gtk.RESPONSE_CLOSE},
	)
	if err != nil || d == nil {
		return
	}
	defer d.Destroy()
	d.SetDefaultSize(880, 600)
	box, _ := d.GetContentArea()
	box.SetMarginStart(10)
	box.SetMarginEnd(10)
	box.SetMarginTop(8)
	box.SetMarginBottom(6)

	// строка параметров: хост A ↔ хост B, путь к файлу
	top, _ := gtk.BoxNew(gtk.ORIENTATION_HORIZONTAL, 6)
	mkCombo := func(pre string) *gtk.ComboBoxText {
		c, _ := gtk.ComboBoxTextNew()
		for i, h := range hosts {
			c.AppendText(h.DisplayName() + " (" + h.IP + ")")
			if pre != "" && h.IP == pre {
				c.SetActive(i)
			}
		}
		top.PackStart(c, false, false, 0)
		return c
	}
	ca := mkCombo(preA)
	lbl, _ := gtk.LabelNew("↔")
	top.PackStart(lbl, false, false, 0)
	cb := mkCombo(preB)

	pathE, _ := gtk.EntryNew()
	pathE.SetPlaceholderText("/etc/ssh/sshd_config — абсолютный путь к файлу на обоих хостах")
	pathE.SetHExpand(true)
	top.PackStart(pathE, true, true, 0)

	btnSave, _ := gtk.ButtonNewWithLabel("Сохранить отчёт…")
	btnSave.SetTooltipText("Сохранить текущий diff в текстовый файл")
	top.PackEnd(btnSave, false, false, 0)
	btnCmp := NewPrimaryButton("Сравнить", "play")
	top.PackEnd(btnCmp, false, false, 0)
	box.PackStart(top, false, false, 4)

	// вывод diff — моноширинный TextView с цветными тегами
	tv, _ := gtk.TextViewNew()
	tv.SetEditable(false)
	tv.SetMonospace(true)
	tv.SetWrapMode(gtk.WRAP_NONE)
	tv.SetLeftMargin(8)
	tv.SetRightMargin(8)
	scroll, _ := gtk.ScrolledWindowNew(nil, nil)
	scroll.SetPolicy(gtk.POLICY_AUTOMATIC, gtk.POLICY_AUTOMATIC)
	scroll.Add(tv)
	box.PackStart(scroll, true, true, 4)

	buf, _ := tv.GetBuffer()
	// цветные теги diff (паттерн diff.go): свойства через map
	buf.CreateTag("invdiffadd", map[string]interface{}{
		"background": "#1d3a2a", "foreground": "#8ce0b0"})
	buf.CreateTag("invdiffdel", map[string]interface{}{
		"background": "#3d2226", "foreground": "#ff9aa5"})

	setDiff := func(lines []string) {
		buf.SetText("")
		for _, l := range lines {
			iter := buf.GetEndIter()
			switch {
			case strings.HasPrefix(l, "+ "):
				buf.InsertWithTagByName(iter, l+"\n", "invdiffadd")
			case strings.HasPrefix(l, "- "):
				buf.InsertWithTagByName(iter, l+"\n", "invdiffdel")
			default:
				buf.Insert(iter, l+"\n")
			}
		}
	}

	currentHosts := func() (string, string) {
		ia, ib := ca.GetActive(), cb.GetActive()
		if ia < 0 || ib < 0 || ia >= len(hosts) || ib >= len(hosts) || ia == ib {
			return "", ""
		}
		return hosts[ia].IP, hosts[ib].IP
	}

	btnSave.Connect("clicked", func() {
		start, end := buf.GetBounds()
		text, _ := buf.GetText(start, end, false)
		if strings.TrimSpace(text) == "" {
			warnDialog(app.window, "Отчёт пуст — сначала выполните сравнение")
			return
		}
		p := fileChooserFiltered(app.window, "Сохранить diff",
			gtk.FILE_CHOOSER_ACTION_SAVE, "diff.txt", nil)
		if p == "" {
			return
		}
		if err := os.WriteFile(p, []byte(text), 0600); err != nil {
			warnDialog(app.window, "Не удалось сохранить: "+err.Error())
			return
		}
		logf("info", "Diff-отчёт сохранён: %s", p)
	})

	btnCmp.Connect("clicked", func() {
		pathRaw, _ := pathE.GetText()
		path := strings.TrimSpace(pathRaw)
		if !strings.HasPrefix(path, "/") {
			warnDialog(app.window, "Укажите абсолютный путь к файлу, начинающийся с «/»")
			return
		}
		ha, hb := currentHosts()
		if ha == "" || hb == "" {
			warnDialog(app.window, "Выберите два разных хоста")
			return
		}
		btnCmp.SetSensitive(false)
		buf.SetText("Загрузка «" + path + "» с " + ha + " и " + hb + "…")
		cmd := "cat -- " + shellQuote(path) + " 2>&1"
		go func() {
			outA, errA := execOnHost(ha, cmd, false)
			outB, errB := execOnHost(hb, cmd, false)
			glib.IdleAdd(func() {
				btnCmp.SetSensitive(true)
				if errA != nil || errB != nil {
					msg := "Не удалось прочитать файл:\n"
					if errA != nil {
						msg += ha + ": " + errA.Error() + "\n"
					}
					if errB != nil {
						msg += hb + ": " + errB.Error()
					}
					warnDialog(app.window, strings.TrimRight(msg, "\n"))
					return
				}
				lines := diffLines(
					strings.Split(strings.TrimRight(outA, "\n"), "\n"),
					strings.Split(strings.TrimRight(outB, "\n"), "\n"),
				)
				setDiff(lines)
				d.SetTitle(fmt.Sprintf("Diff %s: %s ↔ %s", path, ha, hb))
			})
		}()
	})

	d.ShowAll()
}
