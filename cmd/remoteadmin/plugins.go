package main

// plugins.go — вкладка «Плагины» (v1.17.0, п.4 remote.txt: «может быть новые
// плагины?»).
//
// Плагин — пользовательская команда, которую администратор добавляет сам
// (без перекомпиляции) и запускает одним кликом на выделенных хостах.
// Хранение: ~/.config/RemoteAdmin/plugins.json — файл можно также
// редактировать вручную или раздавать между машинами.
// Запуск идёт через общий раннер runParallel, поэтому результаты плагинов
// автоматически попадают в журнал, аудит, webhook и e-mail (категория
// «ручные запуски»).
// По образцу GLPI/Ansible: свои «модули»-инвентарные команды (df, last,
// dnf check-update, rpm -qa) как готовые плитки в интерфейсе.

import (
        "encoding/json"
        "os"
        "path/filepath"
        "strings"

        "github.com/gotk3/gotk3/glib"
        "github.com/gotk3/gotk3/gtk"
)

// Plugin — один пользовательский плагин-команда.
type Plugin struct {
        Name        string `json:"name"`
        Command     string `json:"command"`
        Description string `json:"description,omitempty"`
        Sudo        bool   `json:"sudo,omitempty"` // выполнять с повышением (su на root)
}

// pluginsPath — путь к файлу плагинов пользователя.
func pluginsPath() string {
        dir, err := configDir()
        if err != nil {
                return "plugins.json"
        }
        return filepath.Join(dir, "plugins.json")
}

// seedPlugins — стартовый набор плагинов для РЕД ОС (создаётся один раз).
func seedPlugins() []Plugin {
        return []Plugin{
                {
                        Name:        "Свободное место",
                        Command:     "df -h -x tmpfs -x devtmpfs | awk 'NR==1 || $6!=\"/\"{print}' | head -14",
                        Description: "Разделы, размер, занято и свободно (df -h)",
                },
                {
                        Name:        "Проверить обновления",
                        Command:     "dnf check-update -q 2>&1 | head -25; echo '---'; dnf check-update -q >/dev/null 2>&1 && echo 'Обновлений нет' || echo 'Есть доступные обновления'",
                        Description: "dnf check-update — список пакетов без установки",
                },
                {
                        Name:        "Кто в системе",
                        Command:     "who; echo '---'; last -a -n 8 2>/dev/null | head -10",
                        Description: "Текущие сеансы (who) и последние входы (last)",
                },
                {
                        Name:        "Топ процессов по CPU",
                        Command:     "ps aux --sort=-%cpu | head -9",
                        Description: "9 самых «тяжёлых» процессов по процессору",
                },
        }
}

// loadPlugins читает plugins.json; если файла нет — создаёт с примерами.
func loadPlugins() []Plugin {
        var out []Plugin
        data, err := os.ReadFile(pluginsPath())
        if err == nil {
                if err := json.Unmarshal(data, &out); err != nil || len(out) == 0 {
                        out = seedPlugins()
                }
        } else {
                out = seedPlugins()
                _ = savePlugins(out)
        }
        return out
}

// savePlugins сохраняет список плагинов (JSON с отступами — файл можно
// править руками и раскатывать на другие машины администратора).
func savePlugins(ps []Plugin) error {
        data, err := json.MarshalIndent(ps, "", "  ")
        if err != nil {
                return err
        }
        p := pluginsPath()
        if dir := filepath.Dir(p); dir != "" {
                _ = os.MkdirAll(dir, 0755)
        }
        return os.WriteFile(p, append(data, '\n'), 0600)
}

// ---------- вкладка ----------

const (
        PCOL_NAME = 0
        PCOL_CMD  = 1
        PCOL_DESC = 2
)

// PluginsUI — страница «Плагины».
type PluginsUI struct {
        widget gtk.IWidget
        tree   *gtk.TreeView
        st     *gtk.ListStore
}

func newPluginsUI() *PluginsUI {
        u := &PluginsUI{}
        root := boxNew(gtk.ORIENTATION_VERTICAL, 6)

        // интро — что такое плагины и где хранятся
        intro := labelNew("Плагины — ваши команды, которые запускаются на выделенных хостах одним кликом " +
                "(выделите хосты на вкладке «Хосты», затем нажмите «Запустить»). " +
                "Список хранится в ~/.config/RemoteAdmin/plugins.json — файл можно править вручную и переносить между машинами. " +
                "Результаты попадают в журнал и аудит, уведомления — по включённым категориям e-mail/webhook.")
        intro.SetXAlign(0)
        intro.SetLineWrap(true)
        addClass(intro, "dim")
        root.PackStart(intro, false, false, 0)

        // toolbar — компактный ряд сверху (как на «Сценариях»/«Планировщике»)
        toolbar := boxNew(gtk.ORIENTATION_HORIZONTAL, 6)
        btnRun := buttonNew("Запустить на выделенных")
        addClass(btnRun, "tbtn")
        btnRun.SetTooltipText("Выполнить команду плагина на всех выделенных хостах (Ctrl/Shift + клик на «Хостах»)")
        btnRun.Connect("clicked", func() { u.runSelected() })
        btnAdd := buttonNew("Новый плагин")
        addClass(btnAdd, "tbtn")
        btnAdd.SetTooltipText("Добавить свою команду-плагин")
        btnAdd.Connect("clicked", func() { u.editDialog(nil) })
        btnEdit := buttonNew("Изменить")
        addClass(btnEdit, "tbtn")
        btnEdit.SetTooltipText("Редактировать выбранный плагин")
        btnEdit.Connect("clicked", func() {
                i := u.selectedIndex()
                if i < 0 {
                        warnDialog(app.window, "Выберите плагин в списке")
                        return
                }
                ps := loadPlugins()
                if i < len(ps) {
                        u.editDialog(&ps[i])
                }
        })
        btnDel := buttonNew("Удалить")
        addClass(btnDel, "tbtn")
        btnDel.SetTooltipText("Удалить выбранный плагин из списка")
        btnDel.Connect("clicked", func() { u.deleteSelected() })
        btnEdit2 := buttonNew("Открыть файл")
        addClass(btnEdit2, "tbtn")
        btnEdit2.SetTooltipText("Показать путь к plugins.json в журнале (файл открывается любым редактором)")
        btnEdit2.Connect("clicked", func() {
                logf("info", "📄 Файл плагинов: %s", pluginsPath())
                app.setStatus("Путь к plugins.json — в журнале")
        })
        toolbar.PackStart(btnRun, false, false, 0)
        toolbar.PackStart(btnAdd, false, false, 0)
        toolbar.PackStart(btnEdit, false, false, 0)
        toolbar.PackStart(btnDel, false, false, 0)
        toolbar.PackEnd(btnEdit2, false, false, 0)
        root.PackStart(toolbar, false, false, 0)

        // список плагинов
        u.tree, u.st = makePluginTree()
        sc := scrolled(nil, 0)
        sc.Add(u.tree)
        sc.SetVExpand(true)
        root.PackStart(sc, true, true, 0)

        u.refresh()
        u.widget = root
        return u
}

// makePluginTree — таблица: Имя | Команда | Описание.
func makePluginTree() (*gtk.TreeView, *gtk.ListStore) {
        tv, err := gtk.TreeViewNew()
        if err != nil {
                return nil, nil
        }
        st, err := gtk.ListStoreNew(glib.TYPE_STRING, glib.TYPE_STRING, glib.TYPE_STRING)
        if err != nil {
                return nil, nil
        }
        tv.SetModel(st)
        tv.SetHeadersVisible(true)
        titles := []string{"Плагин", "Команда", "Описание"}
        for i, t := range titles {
                col, _ := gtk.TreeViewColumnNew()
                col.SetTitle(t)
                cell, _ := gtk.CellRendererTextNew()
                col.PackStart(cell, true)
                col.AddAttribute(cell, "text", i)
                if i == PCOL_NAME {
                        col.SetMinWidth(150)
                } else {
                        col.SetExpand(true)
                }
                tv.AppendColumn(col)
        }
        return tv, st
}

// refresh перечитывает plugins.json в таблицу.
func (u *PluginsUI) refresh() {
        if u.st == nil {
                return
        }
        u.st.Clear()
        for _, p := range loadPlugins() {
                iter := u.st.Append()
                cmd := p.Command
                if len(cmd) > 80 {
                        cmd = cmd[:77] + "…"
                }
                cmd = strings.ReplaceAll(cmd, "\n", " ; ")
                desc := p.Description
                if p.Sudo {
                        desc = strings.TrimSpace(desc + " · sudo")
                }
                replaceListRow(u.st, iter, []int{PCOL_NAME, PCOL_CMD, PCOL_DESC},
                        []interface{}{p.Name, cmd, desc})
        }
}

// selectedIndex — индекс выбранного плагина (позиция в loadPlugins()).
func (u *PluginsUI) selectedIndex() int {
        m, iter, ok := selIter(u.tree)
        if !ok {
                return -1
        }
        name := iterGetString(m, iter, PCOL_NAME)
        for i, p := range loadPlugins() {
                if p.Name == name {
                        return i
                }
        }
        return -1
}

// editDialog — форма плагина: имя, команда, описание, sudo.
// p == nil — новый плагин.
func (u *PluginsUI) editDialog(p *Plugin) {
        title := "Новый плагин"
        if p != nil {
                title = "Плагин: " + p.Name
        }
        d, err := gtk.DialogNewWithButtons(title, app.window, gtk.DIALOG_MODAL,
                []interface{}{"Сохранить", gtk.RESPONSE_ACCEPT},
                []interface{}{"Отмена", gtk.RESPONSE_CANCEL},
        )
        if err != nil || d == nil {
                return
        }
        defer d.Destroy()
        d.SetDefaultSize(520, 300)
        box, _ := d.GetContentArea()
        box.SetMarginStart(12)
        box.SetMarginEnd(12)
        box.SetMarginTop(8)
        box.SetMarginBottom(4)

        hint := labelNew("Команда выполняется через SSH на каждом выделенном хосте (shell).\n" +
                "«sudo» — выполнить с повышением прав (используется пароль root из панели «Действия»).")
        hint.SetXAlign(0)
        hint.SetLineWrap(true)
        addClass(hint, "dim")
        box.PackStart(hint, false, false, 4)

        g := mkGrid()

        nameE, _ := gtk.EntryNew()
        nameE.SetPlaceholderText("например: Свободное место")
        cmdE, _ := gtk.EntryNew()
        cmdE.SetPlaceholderText("df -h | head -14")
        cmdE.SetHExpand(true)
        descE, _ := gtk.EntryNew()
        descE.SetPlaceholderText("что делает команда (показывается в списке)")
        sudoC, _ := gtk.CheckButtonNewWithLabel("Выполнять с повышением прав (root)")
        if p != nil {
                nameE.SetText(p.Name)
                cmdE.SetText(p.Command)
                descE.SetText(p.Description)
                sudoC.SetActive(p.Sudo)
        }
        g.attach(labelNew("Название:"), 0, 0, 1, 1)
        g.attach(nameE, 1, 0, 1, 1)
        g.attach(labelNew("Команда:"), 0, 1, 1, 1)
        g.attach(cmdE, 1, 1, 1, 1)
        g.attach(labelNew("Описание:"), 0, 2, 1, 1)
        g.attach(descE, 1, 2, 1, 1)
        g.attach(sudoC, 1, 3, 1, 1)
        box.PackStart(g.w, true, true, 6)
        box.ShowAll()

        if d.Run() != gtk.RESPONSE_ACCEPT {
                return
        }
        name := strings.TrimSpace(entText(nameE))
        cmd := strings.TrimSpace(entText(cmdE))
        if name == "" || cmd == "" {
                warnDialog(app.window, "Укажите название и команду плагина")
                return
        }
        np := Plugin{
                Name:        name,
                Command:     cmd,
                Description: strings.TrimSpace(entText(descE)),
                Sudo:        sudoC.GetActive(),
        }
        ps := loadPlugins()
        if p == nil {
                // если имя совпало — заменяем (правка по месту)
                replaced := false
                for i := range ps {
                        if ps[i].Name == name {
                                ps[i] = np
                                replaced = true
                        }
                }
                if !replaced {
                        ps = append(ps, np)
                }
        } else {
                old := p.Name
                for i := range ps {
                        if ps[i].Name == old {
                                ps[i] = np
                        }
                }
        }
        if err := savePlugins(ps); err != nil {
                warnDialog(app.window, "Не удалось сохранить plugins.json: "+err.Error())
                return
        }
        u.refresh()
        logf("ok", "🧩 Плагин «%s» сохранён (%d шт., %s)", name, len(ps), pluginsPath())
}

// deleteSelected удаляет выбранный плагин после подтверждения.
func (u *PluginsUI) deleteSelected() {
        i := u.selectedIndex()
        if i < 0 {
                warnDialog(app.window, "Выберите плагин в списке")
                return
        }
        ps := loadPlugins()
        if i >= len(ps) {
                return
        }
        name := ps[i].Name
        if !confirmDialog(app.window, "Удалить плагин «"+name+"»?") {
                return
        }
        ps = append(ps[:i], ps[i+1:]...)
        if err := savePlugins(ps); err != nil {
                warnDialog(app.window, "Не удалось сохранить: "+err.Error())
                return
        }
        u.refresh()
        logf("info", "🧩 Плагин «%s» удалён", name)
}

// runSelected — запуск выбранного плагина на выделенных хостах.
func (u *PluginsUI) runSelected() {
        i := u.selectedIndex()
        if i < 0 {
                warnDialog(app.window, "Выберите плагин в списке, затем выделите хосты на вкладке «Хосты»")
                return
        }
        ips, ok := app.hostsUI.requireSelection()
        if !ok {
                return
        }
        if !needCreds() {
                return
        }
        ps := loadPlugins()
        if i >= len(ps) {
                return
        }
        p := ps[i]
        logf("info", "🧩 Плагин «%s»: %d хост(ов)…", p.Name, len(ips))
        app.setStatus("Плагин «" + p.Name + "»…")
        sudo := p.Sudo && store.State.UseRoot
        go runParallel(ips, "Плагин: "+p.Name, func(ip string) (string, error) {
                return execOnHost(ip, p.Command, sudo)
        })
}
