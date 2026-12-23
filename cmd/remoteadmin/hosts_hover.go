package main

// hosts_hover.go — hover-действия в таблице хостов (доработка, Блок 2 п.1):
// при наведении на строку в правой части появляется колонка из трёх
// мини-кнопок: терминал (>_), SFTP (папка) и карточка компьютера (i).
//
// Реализация: три CellRendererPixbuf со статическими пиксель-буфами
// иконок; видимость привязана (AddAttribute "visible") к трём булевым
// колонкам модели, которые включаются только для строки под курсором
// (motion-notify-event) и сбрасываются при уходе курсора. Клик по зоне
// колонки делится на три части — одна иконка = одно действие, без
// выделения строки чекбоксом и без походов в правую панель.

import (
        "github.com/gotk3/gotk3/gdk"
        "github.com/gotk3/gotk3/gtk"
)

// Служебные булевы колонки модели: показывать ли иконку на строке
// под курсором (идут после HCOL_TIP=8).
const (
        HCOL_ACTT = 9  // иконка терминала
        HCOL_ACTF = 10 // иконка SFTP
        HCOL_ACTI = 11 // иконка карточки
)

// setupHostsHover добавляет колонку hover-действий и подключает события
// наведения и клика. Вызывается из makeHostTree (hosts.go).
func setupHostsHover(tv *gtk.TreeView, st *gtk.ListStore) {
        if tv == nil || st == nil {
                return
        }
        pbT := GetIconPixbuf("terminal", 15)
        pbF := GetIconPixbuf("folder", 15)
        pbI := GetIconPixbuf("info", 15)

        mkPix := func(pb *gdk.Pixbuf) *gtk.CellRendererPixbuf {
                cr, _ := gtk.CellRendererPixbufNew()
                if pb != nil {
                        // свойство «pixbuf» принимает GObject — передаём *glib.Object
                        _ = cr.SetProperty("pixbuf", pb.Object)
                }
                return cr
        }
        crT, crF, crI := mkPix(pbT), mkPix(pbF), mkPix(pbI)

        col, _ := gtk.TreeViewColumnNew()
        col.SetTitle("")
        col.SetSizing(gtk.TREE_VIEW_COLUMN_FIXED)
        col.SetFixedWidth(84)
        // v1.27.0: ссылка на колонку для проверки клика — раньше проверялась
        // только СТРОКА (path == hoverPath), и клик по левой трети любой
        // колонки (например, по имени хоста) считался кликом по иконке
        // терминала: приложение молча прыгало на вкладку «Терминалы».
        col.PackStart(crT, false)
        col.PackStart(crF, false)
        col.PackStart(crI, false)
        col.AddAttribute(crT, "visible", HCOL_ACTT)
        col.AddAttribute(crF, "visible", HCOL_ACTF)
        col.AddAttribute(crI, "visible", HCOL_ACTI)
        tv.AppendColumn(col)

        setVis := func(pathStr string, on bool) {
                iter, err := st.GetIterFromString(pathStr)
                if err != nil {
                        return
                }
                _ = st.Set(iter, []int{HCOL_ACTT, HCOL_ACTF, HCOL_ACTI},
                        []interface{}{on, on, on})
        }

        hoverPath := ""
        var hoverCol *gtk.TreeViewColumn = col
        clearHover := func() {
                if hoverPath != "" {
                        setVis(hoverPath, false)
                        hoverPath = ""
                }
        }

        // быстрое действие для хоста строки
        actFor := func(path *gtk.TreePath, idx int) {
                ip := storeValueAt(st, path, HCOL_IP)
                if ip == "" {
                        return
                }
                switch idx {
                case 0: // терминал
                        app.hostsUI.selectHostsByIP([]string{ip})
                        app.activateNav("multiterm")
                        logf("info", "⌨ Терминал: %s", ip)
                case 1: // SFTP
                        app.hostsUI.selectHostsByIP([]string{ip})
                        app.activateNav("sftp")
                        logf("info", "📁 SFTP: %s", ip)
                case 2: // карточка компьютера
                        if app.cardUI != nil {
                                app.cardUI.showFor(ip)
                        }
                        app.activateNav("hostcard")
                }
        }

        tv.Connect("motion-notify-event", func(_ *gtk.TreeView, ev *gdk.Event) bool {
                me := gdk.EventMotionNewFromEvent(ev)
                if me == nil {
                        return false
                }
                mx, my := me.MotionVal()
                path, _, _, _, ok := tv.GetPathAtPos(int(mx), int(my))
                if !ok || path == nil {
                        clearHover()
                        return false
                }
                ps := path.String()
                if ps == hoverPath {
                        return false
                }
                clearHover()
                hoverPath = ps
                setVis(hoverPath, true)
                return false
        })
        tv.Connect("leave-notify-event", func(_ *gtk.TreeView, ev *gdk.Event) bool {
                clearHover()
                return false
        })
        tv.Connect("button-press-event", func(_ *gtk.TreeView, ev *gdk.Event) bool {
                be := gdk.EventButtonNewFromEvent(ev)
                if be == nil {
                        return false
                }
                x, y := int(be.X()), int(be.Y())
                path, tcol, _, _, ok := tv.GetPathAtPos(x, y)
                if !ok || path == nil || tcol == nil {
                        return false
                }
                // клик только по колонке hover-действий и только левой кнопкой.
                // v1.27.0: обязательно сравниваем КОЛОНКУ (нативный указатель
                // GObject — GetPathAtPos возвращает свежую обёртку, сравнивать
                // сами *TreeViewColumn нельзя) и строку под курсором. Клик по
                // остальным колонкам ведёт себя как раньше: выделение строки,
                // двойной клик — карточка компьютера.
                if be.Button() != 1 || path.String() != hoverPath ||
                        hoverCol == nil || tcol.Object.Native() != hoverCol.Object.Native() {
                        return false
                }
                rect := tv.GetCellArea(path, hoverCol)
                if rect == nil {
                        return false
                }
                rx, _, rw, _ := rect.GetRectangleInt()
                rel := x - rx
                w := rw
                if rel < 0 || w <= 0 {
                        return false
                }
                idx := 0
                if rel >= w/3 && rel < 2*w/3 {
                        idx = 1
                } else if rel >= 2*w/3 {
                        idx = 2
                }
                actFor(path, idx)
                return true // клик обработан — строка не выделяется
        })
}

// storeValueAt — строковое значение модели по пути и колонке.
func storeValueAt(st *gtk.ListStore, path *gtk.TreePath, col int) string {
        if st == nil || path == nil {
                return ""
        }
        iter, err := st.GetIter(path)
        if err != nil {
                return ""
        }
        v, err := st.GetValue(iter, col)
        if err != nil || v == nil {
                return ""
        }
        s, err := v.GetString()
        if err != nil {
                return ""
        }
        return s
}
