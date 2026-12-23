package main

// plugins.go — вкладка «Плагины» → «Центр расширений» (v1.25.0, Этап 5 ТЗ
// «Новый дизайн», страница «Плагины» макета remoteadmin3.html).
//
// Плагин — пользовательская команда, которую администратор добавляет сам
// (без перекомпиляции) и запускает одним кликом на выделенных хостах.
// Хранение: ~/.config/RemoteAdmin/plugins.json — файл можно также
// редактировать вручную или раздавать между машинами. Запуск идёт через
// общий раннер runParallel, поэтому результаты плагинов автоматически
// попадают в журнал, аудит, webhook и e-mail (категория «ручные запуски»).
//
// v1.25.0 «Enterprise Desktop 2.0»: страница переведена с таблицы на
// карточки — шапка .rapagehead (заголовок + сводка + кнопки), фильтр
// категорий «пилюлями» и сетка GtkGrid 3 колонки из карточек .racard:
// значок в .dashicon, бейдж категории (.ra-badge-*), меню «•••»
// (Редактировать/Удалить), GtkSwitch «включён» и кнопка
// «Открыть / Запустить» (тот же раннер, что и раньше).
// FlowBox в vendor есть (gtk_since_3_12.go: FlowBoxNew/Insert/…), но
// выбран GtkGrid с SetColumnHomogeneous(true) — гарантированно равные
// колонки «repeat(3, 1fr)» при любой ширине окна, как в макете; режим
// выделения FlowBox карточкам не нужен.

import (
        "encoding/json"
        "fmt"
        "os"
        "path/filepath"
        "strings"
        "sync"

        "github.com/gotk3/gotk3/gdk"
        "github.com/gotk3/gotk3/gtk"
        "github.com/gotk3/gotk3/pango"
)

// Plugin — один пользовательский плагин-команда.
// v1.25.0: добавлены id, категория, значок и флаг «включён». Старые
// plugins.json остаются совместимыми: отсутствующий ключ enabled читается
// как «включён» (разовая миграция — см. loadPlugins), новые поля идут с
// omitempty и не ломают файлы прежних версий.
type Plugin struct {
        ID          string `json:"id,omitempty"`
        Name        string `json:"name"`
        Category    string `json:"category,omitempty"` // Мониторинг | Система | Отчёты | Инструменты | …
        Icon        string `json:"icon,omitempty"`     // путь к PNG/SVG-файлу или имя значка из assets/icons
        Description string `json:"description,omitempty"`
        Command     string `json:"command"`
        Sudo        bool   `json:"sudo,omitempty"` // выполнять с повышением (su на root)
        Enabled     bool   `json:"enabled"`        // без omitempty: «выключен» обязан попадать в файл
}

// pluginCatColors — карта «категория → цвет бейджа» (v1.25.0, Этап 5 ТЗ:
// Мониторинг→blue, Система→yellow, Отчёты→green, прочее→purple; классы
// .ra-badge-* объявлены в theme.go).
var pluginCatColors = map[string]string{
        "Мониторинг":     "blue",
        "Система":        "yellow",
        "Отчёты":         "green",
        "Инструменты":    "purple",
        "Инвентаризация": "blue",
}

// pluginCatColor — класс бейджа для категории (прочее — purple).
func pluginCatColor(cat string) string {
        c := strings.TrimSpace(cat)
        if col, ok := pluginCatColors[c]; ok {
                return col
        }
        return "purple"
}

// pluginCatHex — цвет программной иконки категории (когда librsvg в
// системе нет и карточка рисует line-иконку «plugin» из icons.go).
func pluginCatHex(cat string) string {
        p := currentPalette()
        switch pluginCatColor(cat) {
        case "blue":
                return p.Info
        case "yellow":
                return p.Warn
        case "green":
                return p.Ok
        }
        return p.Accent
}

// pluginCatName — имя категории для бейджа (пустая — «Без категории»).
func pluginCatName(cat string) string {
        if c := strings.TrimSpace(cat); c != "" {
                return c
        }
        return "Без категории"
}

// pluginCategories — уникальные непустые категории в порядке появления.
func pluginCategories(ps []Plugin) []string {
        seen := map[string]bool{}
        out := []string{}
        for _, p := range ps {
                c := strings.TrimSpace(p.Category)
                if c == "" || seen[c] {
                        continue
                }
                seen[c] = true
                out = append(out, c)
        }
        return out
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
// v1.25.0: у каждого плагина категория, значок и «включён».
func seedPlugins() []Plugin {
        return []Plugin{
                {
                        Name:        "Свободное место",
                        Category:    "Мониторинг",
                        Icon:        "disk",
                        Enabled:     true,
                        Command:     "df -h -x tmpfs -x devtmpfs | awk 'NR==1 || $6!=\"/\"{print}' | head -14",
                        Description: "Разделы, размер, занято и свободно (df -h)",
                },
                {
                        Name:        "Проверить обновления",
                        Category:    "Система",
                        Icon:        "gear",
                        Enabled:     true,
                        Command:     "dnf check-update -q 2>&1 | head -25; echo '---'; dnf check-update -q >/dev/null 2>&1 && echo 'Обновлений нет' || echo 'Есть доступные обновления'",
                        Description: "dnf check-update — список пакетов без установки",
                },
                {
                        Name:        "Кто в системе",
                        Category:    "Отчёты",
                        Icon:        "doc",
                        Enabled:     true,
                        Command:     "who; echo '---'; last -a -n 8 2>/dev/null | head -10",
                        Description: "Текущие сеансы (who) и последние входы (last)",
                },
                {
                        Name:        "Топ процессов по CPU",
                        Category:    "Мониторинг",
                        Icon:        "cpu",
                        Enabled:     true,
                        Command:     "ps aux --sort=-%cpu | head -9",
                        Description: "9 самых «тяжёлых» процессов по процессору",
                },
        }
}

// seedPluginsV2 — вторая волна стартовых плагинов (v1.21.0, просьба:
// «добавить еще несколько интересных хороших плагинов»). Добавляются
// ОДИН раз (маркер seeds_v2 в plugins.seeds), повторно не навязываются:
// удалённый пользователем плагин снова не появляется.
// v1.25.0: категория, значок и «включён» у каждого.
func seedPluginsV2() []Plugin {
        return []Plugin{
                {
                        Name:        "Память и swap",
                        Category:    "Мониторинг",
                        Icon:        "ram",
                        Enabled:     true,
                        Command:     "free -m | awk 'NR==1{print} NR==2{printf \"RAM занято: %s из %s МБ\\n\", $3, $2} NR==3{printf \"Swap занято: %s из %s МБ\\n\", $3, $2}'; echo; swapon --show 2>/dev/null || echo 'swap не настроен'",
                        Description: "Использование памяти и подкачки (free, swapon)",
                },
                {
                        Name:        "Сбойные службы",
                        Category:    "Система",
                        Icon:        "shield",
                        Enabled:     true,
                        Command:     "systemctl --failed --no-pager --plain 2>/dev/null | head -15",
                        Description: "Юниты systemd в состоянии failed — что упало и требует внимания",
                },
                {
                        Name:        "Открытые порты",
                        Category:    "Инструменты",
                        Icon:        "globe",
                        Enabled:     true,
                        Command:     "ss -tulpn 2>/dev/null | head -20",
                        Description: "Слушающие порты и их процессы (полные имена процессов — с root-режимом)",
                        Sudo:        true,
                },
                {
                        Name:        "Сети и маршруты",
                        Category:    "Инструменты",
                        Icon:        "terminal",
                        Enabled:     true,
                        Command:     "ip -br a; echo '---'; ip r 2>/dev/null | head -6",
                        Description: "Интерфейсы с адресами и таблица маршрутов одним взглядом",
                },
                {
                        Name:        "Топ процессов по памяти",
                        Category:    "Мониторинг",
                        Icon:        "ram",
                        Enabled:     true,
                        Command:     "ps aux --sort=-%mem | head -9",
                        Description: "9 самых «прожорливых» процессов по оперативной памяти",
                },
                {
                        Name:        "Время и синхронизация",
                        Category:    "Система",
                        Icon:        "clock",
                        Enabled:     true,
                        Command:     "timedatectl 2>/dev/null | head -9 || date; echo '---'; chronyc tracking 2>/dev/null | head -6 || ntpq -p 2>/dev/null | head -6 || echo 'chrony/ntp не найдены'",
                        Description: "Часовой пояс, NTP-синхронизация и смещение времени",
                },
                {
                        Name:        "Журнал ошибок",
                        Category:    "Отчёты",
                        Icon:        "doc",
                        Enabled:     true,
                        Command:     "journalctl -p err -n 15 --no-pager 2>/dev/null | tail -15",
                        Description: "Последние ошибки уровня err и выше (полная картина — с root-режимом)",
                        Sudo:        true,
                },
        }
}

// seedMarkerPath — маркер «вторая волна плагинов уже добавлена».
func seedMarkerPath() string {
        dir, err := configDir()
        if err != nil {
                return "plugins.seeds_v2"
        }
        return filepath.Join(dir, "plugins.seeds_v2")
}

// seedOnce гарантирует однократную миграцию за сеанс.
var seedOnce sync.Once

// ensureSeedPluginsV2 — добавляет недостающие плагины второй волны в
// plugins.json (по имени, существующие не трогают) и ставит маркер.
func ensureSeedPluginsV2() {
        if _, err := os.Stat(seedMarkerPath()); err == nil {
                return // уже сделано ранее
        }
        ps := loadPlugins()
        have := make(map[string]bool, len(ps))
        for _, p := range ps {
                have[p.Name] = true
        }
        added := 0
        for _, sp := range seedPluginsV2() {
                if !have[sp.Name] {
                        ps = append(ps, sp)
                        added++
                }
        }
        if added > 0 {
                _ = savePlugins(ps)
                logf("ok", "🧩 Добавлено стартовых плагинов: %d (полный список — вкладка «Плагины»)", added)
        }
        _ = os.WriteFile(seedMarkerPath(), []byte("v2\n"), 0644)
}

// loadPlugins читает plugins.json; если файла нет — создаёт с примерами.
// v1.25.0: старые файлы (без ключа «enabled») мигрируют один раз — все
// существующие плагины помечаются включёнными и файл пересохраняется с
// явными ключами; после этого пользовательские «выключен» сохраняются как
// есть. Наличие ключа у любого плагина означает «новый формат».
func loadPlugins() []Plugin {
        var out []Plugin
        data, err := os.ReadFile(pluginsPath())
        if err == nil {
                if err := json.Unmarshal(data, &out); err != nil || len(out) == 0 {
                        out = seedPlugins()
                } else {
                        // разовая миграция «плоского» формата: у старых плагинов нет
                        // ключа enabled — считаем их включёнными и записываем обратно
                        var probe []struct {
                                Enabled *bool `json:"enabled"`
                        }
                        legacy := true
                        if json.Unmarshal(data, &probe) == nil {
                                for _, q := range probe {
                                        if q.Enabled != nil {
                                                legacy = false
                                                break
                                        }
                                }
                        }
                        if legacy {
                                for i := range out {
                                        out[i].Enabled = true
                                }
                                _ = savePlugins(out)
                        }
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

// ---------- вкладка (v1.25.0 «Центр расширений») ----------

// PluginsUI — страница «Плагины». Поле widget (gtk.IWidget) сохранено:
// ui.go добавляет страницу через app.pages.AddNamed(app.pluginsUI.widget,
// "plugins") и вызывает refresh() при каждом открытии страницы.
type PluginsUI struct {
        widget    gtk.IWidget
        grid      *gtk.Grid              // сетка карточек 3×N (равные колонки)
        emptyLbl  *gtk.Label             // .raempty — сообщение пустого фильтра
        catRow    *gtk.Box               // ряд «пилюль» фильтра категорий
        sub       *gtk.Label             // подзаголовок шапки («N плагинов · M включено»)
        catCSS    *gtk.CssProvider       // локальные стили «пилюль» (палитра — при refresh)
        category  string                 // активный фильтр (пусто = «Все»)
        iconCache map[string]*gdk.Pixbuf // кэш значков карточек (имя|размер)
}

func newPluginsUI() *PluginsUI {
        u := &PluginsUI{iconCache: map[string]*gdk.Pixbuf{}}
        root := boxNew(gtk.ORIENTATION_VERTICAL, 6)

        // шапка страницы (v1.25.0 .rapagehead): заголовок + сводка слева,
        // плоские кнопки справа — как в макете remoteadmin3.html
        head := boxNew(gtk.ORIENTATION_HORIZONTAL, 8)
        addClass(head, "rapagehead")
        tt := boxNew(gtk.ORIENTATION_VERTICAL, 1)
        big := labelNew("Центр расширений")
        addClass(big, "big")
        big.SetXAlign(0)
        tt.PackStart(big, false, false, 0)
        u.sub = labelNew("")
        addClass(u.sub, "dim")
        u.sub.SetXAlign(0)
        tt.PackStart(u.sub, false, false, 0)
        head.PackStart(tt, true, true, 0)

        btnFile := buttonNew("plugins.json")
        addClass(btnFile, "flat")
        btnFile.SetTooltipText("Показать путь к файлу плагинов в журнале (файл открывается любым редактором и переносится между машинами)")
        btnFile.Connect("clicked", func() {
                logf("info", "📄 Файл плагинов: %s", pluginsPath())
                app.setStatus("Путь к plugins.json — в журнале")
        })
        head.PackEnd(btnFile, false, false, 0)

        btnAdd := buttonNew("Добавить")
        addClass(btnAdd, "flat")
        btnAdd.SetTooltipText("Добавить свою команду-плагин (сохранится в plugins.json)")
        btnAdd.Connect("clicked", func() { u.editDialog(nil) })
        head.PackEnd(btnAdd, false, false, 0)
        root.PackStart(head, false, false, 2)

        // фильтр категорий: «Все» + уникальные категории из plugins.json
        u.catRow = boxNew(gtk.ORIENTATION_HORIZONTAL, 4)
        root.PackStart(u.catRow, false, false, 0)

        // короткая подсказка (v1.25.0 .rahint): как пользоваться карточками
        hint := labelNew("Выделите хосты на вкладке «Хосты» и нажмите «Открыть / Запустить» на карточке — " +
                "команда выполнится на каждом хосте через SSH и попадёт в журнал и аудит. " +
                "Переключатель включает/отключает плагин, меню «•••» — правка и удаление.")
        hint.SetXAlign(0)
        hint.SetLineWrap(true)
        addClass(hint, "rahint")
        root.PackStart(hint, false, false, 0)

        // сетка карточек в прокрутке
        u.grid = makePluginGrid()
        inner := boxNew(gtk.ORIENTATION_VERTICAL, 4)
        inner.PackStart(u.grid, false, false, 0)
        u.emptyLbl = labelNew("Плагинов нет")
        addClass(u.emptyLbl, "raempty")
        u.emptyLbl.SetXAlign(0)
        u.emptyLbl.SetHAlign(gtk.ALIGN_START)
        inner.PackStart(u.emptyLbl, false, false, 8)
        sc := scrolled(inner, 0)
        sc.SetVExpand(true)
        root.PackStart(sc, true, true, 0)

        u.refresh()
        u.widget = root
        return u
}

// makePluginGrid — сетка карточек плагинов (v1.25.0, Этап 5). Три равные
// колонки SetColumnHomogeneous — точный аналог «repeat(3, minmax(0,1fr))»
// из макета; FlowBox (есть в vendor) даёт неоднородную ширину последних
// строк и режим выделения, который карточкам не нужен.
func makePluginGrid() *gtk.Grid {
        g, _ := gtk.GridNew()
        // v1.27.0: компактнее — расстояние между карточками 10px вместо 14px
        g.SetRowSpacing(10)
        g.SetColumnSpacing(10)
        g.SetColumnHomogeneous(true)
        return g
}

// applyCatCSS — локальные стили «пилюль» фильтра категорий (v1.25.0):
// активная — акцентная заливка, неактивная — прозрачная с цветом подписи
// (как в макете). Провайдер пересобирается при каждом refresh(), поэтому
// смена темы подхватывается при следующем открытии страницы.
func (u *PluginsUI) applyCatCSS() {
        p := currentPalette()
        css := fmt.Sprintf(`
.pcat { padding: 3px 14px; min-height: 22px; border-radius: 14px; font-weight: 600; }
.pcat label { font-size: 12px; }
.pcat-on { background-image: none; background-color: %s; color: %s; border-color: %s; }
.pcat-on:hover { background-color: %s; }
.pcat-off { background-image: none; background-color: transparent; color: %s; border-color: transparent; }
.pcat-off:hover { background-image: none; background-color: %s; color: %s; }
`, p.Accent, p.OnAccent, p.Accent, p.AccentDim, p.Dim, p.Hover, p.Text)
        prov, err := gtk.CssProviderNew()
        if err != nil {
                u.catCSS = nil
                return
        }
        if err := prov.LoadFromData(css); err != nil {
                u.catCSS = nil
                return
        }
        u.catCSS = prov
}

// buildCatRow — ряд «пилюль»: «Все» + уникальные категории из plugins.json
// (порядок появления). Активная категория — .pcat-on. Обычные кнопки с
// явными классами вместо GtkToggleButton: глобальная тема перекрывает
// состояние :checked, и активная пилюля была бы неотличима.
func (u *PluginsUI) buildCatRow(ps []Plugin) {
        if u.catRow == nil {
                return
        }
        u.catRow.GetChildren().Foreach(func(item interface{}) {
                if w, ok := item.(*gtk.Widget); ok {
                        u.catRow.Remove(w)
                }
        })
        u.applyCatCSS()
        if u.catCSS == nil {
                return
        }
        cats := append([]string{"Все"}, pluginCategories(ps)...)
        for _, c := range cats {
                b := buttonNew(c)
                if sc, err := b.GetStyleContext(); err == nil {
                        sc.AddProvider(u.catCSS, uint(gtk.STYLE_PROVIDER_PRIORITY_APPLICATION))
                }
                addClass(b, "pcat")
                if (c == "Все" && u.category == "") || c == u.category {
                        addClass(b, "pcat-on")
                } else {
                        addClass(b, "pcat-off")
                }
                cat := c
                b.Connect("clicked", func() {
                        switch {
                        case cat == "Все":
                                u.category = ""
                        case u.category == cat:
                                u.category = "" // повторный клик по активной — возврат к «Все»
                        default:
                                u.category = cat
                        }
                        u.refresh()
                })
                u.catRow.PackStart(b, false, false, 0)
        }
        u.catRow.ShowAll()
}

// pluginIcon — GtkImage карточки (v1.25.0). Порядок: p.Icon — путь к
// существующему файлу → миниатюра 26px (gdk.PixbufNewFromFileAtScale);
// p.Icon — имя из assets/icons (dash, server, cpu, ram, disk, terminal,
// plugins, folder, clock, doc, shield, play, globe, gear, search, bell,
// menu) или значок icons.go → GetIconPixbuf; ничего не подошло →
// GetIconPixbuf("plugins"); librsvg недоступен → программная line-иконка
// «plugin» (icons.go), окрашенная в цвет категории.
func (u *PluginsUI) pluginIcon(p *Plugin) *gtk.Image {
        img, _ := gtk.ImageNew()
        if p.Icon != "" {
                if _, err := os.Stat(p.Icon); err == nil {
                        if pb, err := gdk.PixbufNewFromFileAtScale(p.Icon, 22, 22, true); err == nil && pb != nil {
                                img.SetFromPixbuf(pb)
                                return img
                        }
                }
                if pb := u.cachedIcon(p.Icon); pb != nil {
                        img.SetFromPixbuf(pb)
                        return img
                }
        }
        if pb := u.cachedIcon("plugins"); pb != nil {
                img.SetFromPixbuf(pb)
                return img
        }
        setIcon(img, "plugin", pluginCatHex(p.Category), 22)
        return img
}

// cachedIcon — GetIconPixbuf с кэшем карточки (SVG-загрузчик librsvg
// пишет временный файл на каждый вызов — не повторяем это на каждый чих).
func (u *PluginsUI) cachedIcon(name string) *gdk.Pixbuf {
        if pb, ok := u.iconCache[name]; ok {
                return pb
        }
        pb := GetIconPixbuf(name, 22)
        if pb == nil {
                return nil // не кэшируем неудачу — тема может смениться
        }
        u.iconCache[name] = pb
        return pb
}

// pluginCard — карточка плагина (v1.25.0, макет remoteadmin3.html):
// верхняя строка «значок в квадрате · бейдж категории · •••», название
// (bold), описание (dim, до 2 строк), низ «GtkSwitch · Открыть/Запустить».
func (u *PluginsUI) pluginCard(ps []Plugin, i int) *gtk.Box {
        p := &ps[i]
        card := NewCard()
        addClass(card, "plugcard") // v1.27.0: компактная карточка (см. theme.go)

        // верхняя строка
        top := boxNew(gtk.ORIENTATION_HORIZONTAL, 8)
        sq := boxNew(gtk.ORIENTATION_HORIZONTAL, 0)
        addClass(sq, "dashicon")
        sq.PackStart(u.pluginIcon(p), false, false, 0)
        top.PackStart(sq, false, false, 0)
        top.PackStart(NewBadge(pluginCatName(p.Category), pluginCatColor(p.Category)), false, false, 0)
        top.PackStart(labelNew(""), true, true, 0) // распорка
        more := buttonNew("•••")
        addClass(more, "flat")
        addClass(more, "btn-sm") // v1.27.0: компактная кнопка
        more.SetTooltipText("Редактировать или удалить плагин")
        more.Connect("clicked", func() { u.cardMenu(ps, i) })
        top.PackStart(more, false, false, 0)
        card.PackStart(top, false, false, 0)

        // название и описание
        name := labelNew("")
        name.SetMarkup("<b>" + escapeMarkup(p.Name) + "</b>")
        name.SetXAlign(0)
        card.PackStart(name, false, false, 0)

        descText := strings.TrimSpace(p.Description)
        if descText == "" {
                // без описания — сама команда одной строкой
                descText = strings.ReplaceAll(p.Command, "\n", " ; ")
                if len(descText) > 90 {
                        descText = descText[:87] + "…"
                }
        }
        if p.Sudo {
                descText = strings.TrimSpace(descText + " · sudo")
        }
        desc := labelNew(descText)
        addClass(desc, "radim")
        desc.SetXAlign(0)
        desc.SetLineWrap(true)
        desc.SetLineWrapMode(pango.WRAP_WORD_CHAR)
        desc.SetEllipsize(pango.ELLIPSIZE_END)
        desc.SetLines(2) // v1.25.0: карточки ровные — не более двух строк
        card.PackStart(desc, false, false, 0)

        // низ: переключатель «включён» и кнопка запуска
        foot := boxNew(gtk.ORIENTATION_HORIZONTAL, 8)
        sw, _ := gtk.SwitchNew()
        sw.SetActive(p.Enabled) // состояние ставим ДО подключения сигнала
        sw.SetTooltipText("Включён — плагин запускается и отображается активным")
        foot.PackStart(sw, false, false, 0)
        foot.PackStart(labelNew(""), true, true, 0) // распорка
        run := buttonNew("Открыть / Запустить")
        addClass(run, "actbtn")
        addClass(run, "btn-sm") // v1.27.0: компактная кнопка в карточке
        run.SetSensitive(p.Enabled) // как в макете: выключенный плагин не открывается
        run.SetTooltipText("Выполнить команду плагина на выделенных хостах (выделите хосты на вкладке «Хосты»)")
        run.Connect("clicked", func() { u.runPlugin(&ps[i]) })
        foot.PackStart(run, false, false, 0)
        card.PackStart(foot, false, false, 0)

        // переключатель: сохраняем состояние в plugins.json, кнопка
        // «Открыть / Запустить» гаснет у выключенного плагина
        sw.Connect("notify::active", func() {
                on := sw.GetActive()
                if p.Enabled == on {
                        return
                }
                p.Enabled = on
                run.SetSensitive(on)
                if err := savePlugins(ps); err != nil {
                        warnDialog(app.window, "Не удалось сохранить plugins.json: "+err.Error())
                        p.Enabled = !on
                        run.SetSensitive(!on)
                        sw.SetActive(!on) // повторный notify::active выйдет по равенству
                        return
                }
                if on {
                        logf("info", "🧩 Плагин «%s» включён", p.Name)
                } else {
                        logf("info", "🧩 Плагин «%s» отключён", p.Name)
                }
                u.setSub(ps)
        })
        return card
}

// cardMenu — меню «•••» карточки: Редактировать / Удалить. Паттерн показа
// тот же, что у плиток «Веб-панели» (tileMenu в webpanels.go): GtkMenu +
// PopupAtPointer.
func (u *PluginsUI) cardMenu(ps []Plugin, i int) {
        menu, err := gtk.MenuNew()
        if err != nil {
                return
        }
        mi := func(title string, fn func()) {
                it, err := gtk.MenuItemNewWithLabel(title)
                if err != nil {
                        return
                }
                it.Connect("activate", fn)
                menu.Append(it)
        }
        mi("Редактировать…", func() { u.editDialog(&ps[i]) })
        mi("Удалить", func() { u.deletePlugin(&ps[i]) })
        menu.ShowAll()
        menu.PopupAtPointer(nil)
}

// deletePlugin — удалить плагин с подтверждением (confirmDialog — как на
// «Хостах»/«Веб-панелях»). Совпадение — по id (v1.25.0), для старых
// записей без id — по имени.
func (u *PluginsUI) deletePlugin(p *Plugin) {
        if p == nil {
                return
        }
        if !confirmDialog(app.window, "Удалить плагин «"+p.Name+"»?\nСтрока будет убрана из plugins.json (восстановить можно только вручную).") {
                return
        }
        ps := loadPlugins()
        same := func(q Plugin) bool {
                if p.ID != "" && q.ID != "" {
                        return q.ID == p.ID
                }
                return q.Name == p.Name
        }
        list := make([]Plugin, 0, len(ps))
        for _, q := range ps {
                if !same(q) {
                        list = append(list, q)
                }
        }
        if len(list) == len(ps) {
                return
        }
        if err := savePlugins(list); err != nil {
                warnDialog(app.window, "Не удалось сохранить: "+err.Error())
                return
        }
        u.refresh()
        logf("info", "🧩 Плагин «%s» удалён", p.Name)
}

// runPlugin — запуск КОНКРЕТНОГО плагина на выделенных хостах (v1.25.0:
// общий код прежнего runSelected, точка вызова — карточка). Тот же раннер
// runParallel, поэтому результаты попадают в журнал, аудит и уведомления.
func (u *PluginsUI) runPlugin(p *Plugin) {
        if p == nil {
                return
        }
        if !p.Enabled {
                warnDialog(app.window, "Плагин «"+p.Name+"» отключён — включите переключатель на карточке")
                return
        }
        ips, ok := app.hostsUI.requireSelection()
        if !ok {
                return
        }
        if !needCreds() {
                return
        }
        logf("info", "🧩 Плагин «%s»: %d хост(ов)…", p.Name, len(ips))
        app.setStatus("Плагин «" + p.Name + "»…")
        sudo := p.Sudo && store.State.UseRoot
        go runParallel(ips, "Плагин: "+p.Name, func(ip string) (string, error) {
                return execOnHost(ip, p.Command, sudo)
        })
}

// editDialog — форма плагина: название, команда, описание, категория, sudo.
// p == nil — новый плагин (поддерживалось и раньше, сохранено).
// v1.25.0: добавлена категория (ComboBoxText: фиксированный список +
// категории, уже встречающиеся в plugins.json).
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
        d.SetDefaultSize(520, 340)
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
        descE.SetPlaceholderText("что делает команда (показывается в карточке)")
        sudoC, _ := gtk.CheckButtonNewWithLabel("Выполнять с повышением прав (root)")

        // категория: «из коробки» + категории, уже существующие в файле
        catC, _ := gtk.ComboBoxTextNew()
        cats := []string{"Мониторинг", "Система", "Отчёты", "Инструменты", "Инвентаризация"}
        for _, c := range pluginCategories(loadPlugins()) {
                if !containsStr(cats, c) {
                        cats = append(cats, c)
                }
        }
        curCat := "Инструменты"
        if p != nil && strings.TrimSpace(p.Category) != "" {
                curCat = strings.TrimSpace(p.Category)
        }
        if !containsStr(cats, curCat) {
                cats = append([]string{curCat}, cats...) // своя категория — первой строкой
        }
        catIdx := 0
        for i, c := range cats {
                catC.AppendText(c)
                if c == curCat {
                        catIdx = i
                }
        }
        catC.SetActive(catIdx)
        catC.SetHExpand(true)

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
        g.attach(labelNew("Категория:"), 0, 3, 1, 1)
        g.attach(catC, 1, 3, 1, 1)
        g.attach(sudoC, 1, 4, 1, 1)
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
                ID:          newPanelID(),
                Name:        name,
                Category:    "Инструменты",
                Command:     cmd,
                Description: strings.TrimSpace(entText(descE)),
                Sudo:        sudoC.GetActive(),
                Enabled:     true, // новый плагин включён по умолчанию
        }
        if t := strings.TrimSpace(catC.GetActiveText()); t != "" {
                np.Category = t
        }
        if p != nil {
                np.ID = p.ID // правка — идентификатор сохраняется
                // состояние «включён» не меняется из формы — только переключателем
                np.Enabled = p.Enabled
        }
        ps := loadPlugins()
        if p == nil {
                // если имя совпало — заменяем (правка по месту)
                replaced := false
                for i := range ps {
                        if ps[i].Name == name {
                                np.ID = ps[i].ID // идентификатор уже есть — не плодим дубли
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
                        if ps[i].Name == old || (p.ID != "" && ps[i].ID == p.ID) {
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

// containsStr — входит ли s в список (в plugins.go хватает простого цикла,
// чтобы тянуть slices ради одного вызова).
func containsStr(list []string, s string) bool {
        for _, v := range list {
                if v == s {
                        return true
                }
        }
        return false
}

// refresh перечитывает plugins.json и пересобирает сетку карточек с
// текущим фильтром категории. Сигнатура сохранена: ui.go вызывает
// refresh() при каждом открытии страницы (v1.25.0: вместо таблицы —
// карточки; фильтр категории «пилюлями»).
func (u *PluginsUI) refresh() {
        if u.grid == nil {
                return
        }
        ps := loadPlugins()
        u.setSub(ps)
        // v1.25.0: активная категория могла исчезнуть (удалён последний
        // плагин этой категории) — возвращаемся к «Все», иначе сетка
        // осталась бы пустой без активной «пилюли».
        if u.category != "" && !containsStr(pluginCategories(ps), u.category) {
                u.category = ""
        }
        u.buildCatRow(ps)

        // очистка сетки
        u.grid.GetChildren().Foreach(func(item interface{}) {
                if w, ok := item.(*gtk.Widget); ok {
                        u.grid.Remove(w)
                }
        })

        // карточки по фильтру (колонки/строки сетки 3×N)
        n := 0
        for i := range ps {
                p := ps[i]
                if u.category != "" && strings.TrimSpace(p.Category) != u.category {
                        continue
                }
                u.grid.Attach(u.pluginCard(ps, i), n%3, n/3, 1, 1)
                n++
        }
        u.grid.ShowAll() // новые карточки нужно показать явно

        if n == 0 {
                if u.category != "" {
                        u.emptyLbl.SetText("В категории «" + u.category + "» нет плагинов — нажмите «Добавить» и выберите эту категорию")
                } else {
                        u.emptyLbl.SetText("Плагинов нет — добавьте первый командой «Добавить»")
                }
        }
        u.emptyLbl.SetVisible(n == 0)
}

// setSub — сводка в шапке страницы (v1.25.0, как в макете:
// «N плагинов · M включено»). Обновляется при refresh и по переключателю.
func (u *PluginsUI) setSub(ps []Plugin) {
        if u.sub == nil {
                return
        }
        en := 0
        for _, p := range ps {
                if p.Enabled {
                        en++
                }
        }
        u.sub.SetText(fmt.Sprintf("%d плагинов · %d включено", len(ps), en))
}
