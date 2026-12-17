package main

// playbook_yaml.go — обмен плейбуками с настоящим ansible (v1.15.0).
//
// Экспорт: список задач RemoteAdmin → ansible playbook.yml. Файл валиден
// для ansible-playbook (shell/command/script/copy/replace/systemd/dnf),
// а исходные типы задач дополнительно сохраняются в комментариях «# ra:»,
// поэтому экспортированный файл можно импортировать обратно без потерь.
//
// Импорт: читается и наш формат (по «# ra:»), и стандартный YAML плейбуков
// ansible (name/shell/command/script/copy/replace/systemd/dnf/yum/become).
// Парсер — строчный и толерантный: ansible-библиотека не тянется в бинарник,
// а полный YAML не нужен для типовых плейбуков.

import (
        "fmt"
        "os"
        "strings"

        "github.com/gotk3/gotk3/gdk"
        "github.com/gotk3/gotk3/gtk"
)

// ---------- экспорт ----------

// yamlQ печатает скаляр в безопасной форме: обычный текст, одинарные кавычки
// или блочный литерал для многострочных значений.
func yamlQ(sb *strings.Builder, key, val string, indent int) {
        pad := strings.Repeat(" ", indent)
        val = strings.ReplaceAll(val, "\r\n", "\n")
        if strings.Contains(val, "\n") {
                // блочный литерал: строки сохраняются как есть
                fmt.Fprintf(sb, "%s%s: |\n", pad, key)
                for _, l := range strings.Split(val, "\n") {
                        if l == "" {
                                sb.WriteString(pad + "  \n")
                        } else {
                                fmt.Fprintf(sb, "%s  %s\n", pad, l)
                        }
                }
                return
        }
        if val == "" {
                fmt.Fprintf(sb, "%s%s: \"\"\n", pad, key)
                return
        }
        needsQuote := strings.HasPrefix(val, " ") || strings.HasSuffix(val, " ") ||
                strings.ContainsAny(val[:1], "&*!|>%@`{}[]#\"',:?-") ||
                strings.Contains(val, ": ") || strings.Contains(val, " #") ||
                strings.HasPrefix(val, "#") || strings.Contains(val, "\t")
        if needsQuote {
                fmt.Fprintf(sb, "%s%s: '%s'\n", pad, key, strings.ReplaceAll(val, "'", "''"))
                return
        }
        fmt.Fprintf(sb, "%s%s: %s\n", pad, key, val)
}

// raComment — маркер исходной задачи для точного обратного импорта.
func raComment(t PlaybookTask) string {
        var b strings.Builder
        b.WriteString("# ra: type=" + t.Type)
        if t.Root {
                b.WriteString(" root=true")
        }
        if t.RunIf != "" && t.RunIf != "always" {
                b.WriteString(" run_if=" + t.RunIf)
        }
        if t.Action != "" {
                b.WriteString(" action=" + t.Action)
        }
        if t.TimeoutSec > 0 {
                b.WriteString(fmt.Sprintf(" timeout=%d", t.TimeoutSec))
        }
        if t.AllowRetry {
                b.WriteString(fmt.Sprintf(" retry=%d/%d", t.RetryCount, t.RetryDelaySec))
        }
        return b.String()
}

// exportPlaybookYAML собирает текст ansible-плейбука из списка задач
// (параметры передаются явно — тестируемость; диалог подаёт данные store).
func exportPlaybookYAML(name string, tasks []PlaybookTask, varsMap map[string]string) string {
        var sb strings.Builder
        if strings.TrimSpace(name) == "" {
                name = "RemoteAdmin playbook"
        }
        fmt.Fprintf(&sb, "# Плейбук «%s» — экспорт из RemoteAdmin %s\n", name, AppVersion)
        sb.WriteString("# Запуск: ansible-playbook playbook.yml\n")
        sb.WriteString("# Комментарии «# ra:» хранят исходные типы задач RemoteAdmin —\n")
        sb.WriteString("# файл можно импортировать обратно без потерь.\n")
        sb.WriteString("---\n")
        fmt.Fprintf(&sb, "- name: %s\n", yamlSafeSingle(name))
        sb.WriteString("  hosts: all\n")
        sb.WriteString("  gather_facts: false\n")
        if len(varsMap) > 0 {
                sb.WriteString("  vars:\n")
                for _, k := range sortedKeys(varsMap) {
                        yamlQ(&sb, k, varsMap[k], 4)
                }
        }
        sb.WriteString("  tasks:\n")
        for _, t := range tasks {
                emitTaskYAML(&sb, t)
        }
        return sb.String()
}

// sortedKeys — детерминированный порядок ключей vars.
func sortedKeys(m map[string]string) []string {
        out := make([]string, 0, len(m))
        for k := range m {
                out = append(out, k)
        }
        for i := 0; i+1 < len(out); i++ {
                for j := i + 1; j < len(out); j++ {
                        if out[j] < out[i] {
                                out[i], out[j] = out[j], out[i]
                        }
                }
        }
        return out
}

// yamlSafeSingle — значение для однострочного «name: …» (в кавычках).
func yamlSafeSingle(s string) string {
        s = strings.ReplaceAll(s, "\n", " ")
        return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// emitTaskYAML выводит одну задачу в формате ansible.
func emitTaskYAML(sb *strings.Builder, t PlaybookTask) {
        step := t.StepTitle()
        fmt.Fprintf(sb, "    - name: %s\n", yamlSafeSingle(step))
        fmt.Fprintf(sb, "      %s\n", raComment(t))
        if t.Root {
                sb.WriteString("      become: true\n")
        }
        switch t.Type {
        case "command":
                if strings.Contains(t.Source, "\n") {
                        yamlQ(sb, "shell", t.Source, 6)
                } else {
                        yamlQ(sb, "shell", t.Source, 6)
                }
        case "script":
                yamlQ(sb, "script", t.Source, 6)
        case "copy":
                yamlQ(sb, "copy", t.Source, 6)
                yamlQ(sb, "dest", t.Dest, 8)
        case "replace":
                yamlQ(sb, "path", t.Dest, 6)
                yamlQ(sb, "regexp", t.Search, 8)
                yamlQ(sb, "replace", t.Replace, 8)
                if len(t.PostCommands) > 0 {
                        yamlQ(sb, "after", strings.Join(t.PostCommands, "\n"), 8)
                }
        case "service":
                sb.WriteString("      systemd:\n")
                yamlQ(sb, "name", t.Source, 8)
                yamlQ(sb, "state", t.Action, 8)
        case "package":
                st := map[string]string{"install": "present", "remove": "absent", "upgrade": "latest", "info": "present"}[t.Action]
                if st == "" {
                        st = "present"
                }
                sb.WriteString("      dnf:\n")
                yamlQ(sb, "name", t.Source, 8)
                yamlQ(sb, "state", st, 8)
        default:
                // replace_with_cmds / edit — прямого аналога в ansible нет,
                // сохраняем команду как shell (исходный тип — в «# ra:»).
                yamlQ(sb, "shell", t.Source, 6)
                if len(t.PostCommands) > 0 {
                        yamlQ(sb, "after", strings.Join(t.PostCommands, "\n"), 8)
                }
        }
}

// ---------- импорт ----------

type yamlTaskDraft struct {
        indent  int
        name    string
        become  bool
        keys    map[string]string // простые ключи уровня задачи
        blocks  map[string]string // блочные скаляры (|) по ключу
        raType  string
        raRoot  bool
        raRunIf string
        raAct   string
        raTO    int
        raRetry [2]int
}

// yamlUnq снимает одинарные/двойные кавычки YAML-скаляра
// (с корректной обратной заменой ” → ' и \" → ").
func yamlUnq(s string) string {
        if len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'' {
                return strings.ReplaceAll(s[1:len(s)-1], "''", "'")
        }
        if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
                u := s[1 : len(s)-1]
                u = strings.ReplaceAll(u, "\\\"", "\"")
                u = strings.ReplaceAll(u, "\\\\", "\\")
                return u
        }
        return s
}

// serviceStateRa — синонимы состояний ansible → действия RemoteAdmin.
func serviceStateRa(s string) string {
        return map[string]string{"restarted": "restart", "started": "start", "stopped": "stop", "reloaded": "reload"}[s]
}

// importPlaybookYAML разбирает YAML-плейбук: возвращает задачи и переменные.
func importPlaybookYAML(text string) (tasks []PlaybookTask, vars map[string]string, warns []string) {
        vars = map[string]string{}
        lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")

        section := "" // "" | "vars" | "tasks"
        var cur *yamlTaskDraft
        var blockKey string
        var blockIndent int
        var listKey string

        flush := func() {
                if cur != nil {
                        t, w := draftToTask(cur)
                        if t.Type != "" {
                                tasks = append(tasks, t)
                        } else if w != "" {
                                warns = append(warns, w)
                        }
                        cur = nil
                }
                blockKey = ""
                listKey = ""
        }

        for _, raw := range lines {
                line := strings.TrimRight(raw, " \t")
                trimmed := strings.TrimSpace(line)
                if trimmed == "" || trimmed == "---" {
                        continue
                }
                indent := len(line) - len(strings.TrimLeft(line, " "))

                // блочные скаляры: строки глубже blockIndent
                if blockKey != "" && cur != nil && indent > blockIndent {
                        prev := cur.blocks[blockKey]
                        if prev != "" {
                                prev += "\n"
                        }
                        cur.blocks[blockKey] = prev + trimmed
                        continue
                }
                blockKey = ""

                if strings.HasPrefix(trimmed, "#") {
                        // маркер RemoteAdmin «# ra: …» относится к СЛЕДУЮЩЕЙ задаче
                        if strings.HasPrefix(trimmed, "# ra:") {
                                if cur == nil {
                                        cur = &yamlTaskDraft{keys: map[string]string{}, blocks: map[string]string{}}
                                }
                                parseRaMarker(cur, strings.TrimPrefix(trimmed, "# ra:"))
                        }
                        continue
                }

                // новая секция
                if strings.HasPrefix(trimmed, "- ") || trimmed == "-" {
                        if section == "vars" {
                                section = "" // vars закончились
                        }
                        if section == "tasks" && cur != nil && indent > cur.indent {
                                // элемент списка внутри параметра модуля
                                // (например dnf: name: - htop)
                                if listKey != "" {
                                        item := strings.TrimSpace(strings.TrimPrefix(trimmed, "-"))
                                        item = strings.Trim(item, "'\"")
                                        prev := cur.keys[listKey]
                                        if prev != "" {
                                                prev += ", "
                                        }
                                        cur.keys[listKey] = prev + item
                                }
                                continue
                        }
                        if section == "tasks" {
                                flush()
                                cur = &yamlTaskDraft{keys: map[string]string{}, blocks: map[string]string{}, indent: indent}
                                listKey = ""
                                body := strings.TrimSpace(strings.TrimPrefix(trimmed, "-"))
                                if body != "" {
                                        applyTaskLine(cur, body, indent+2)
                                }
                                continue
                        }
                }

                // ключ: значение
                if i := strings.Index(trimmed, ":"); i >= 0 && (strings.HasSuffix(trimmed, ":") || strings.HasPrefix(trimmed[i+1:], " ") || trimmed[i+1:] == "") {
                        key := strings.TrimSpace(trimmed[:i])
                        val := strings.TrimSpace(trimmed[i+1:])
                        key = strings.TrimPrefix(key, "ansible.builtin.")
                        key = strings.TrimPrefix(key, "ansible.windows.")

                        switch {
                        case key == "tasks" && val == "":
                                flush()
                                section = "tasks"
                                continue
                        case key == "vars" && val == "":
                                flush()
                                section = "vars"
                                continue
                        case key == "hosts" || key == "name" && section == "":
                                // заголовок плейбука — не задача
                                continue
                        }

                        if val == "|" || val == "|-" || val == ">" || val == ">-" {
                                if section == "tasks" && cur != nil {
                                        blockKey = key
                                        blockIndent = indent
                                        cur.blocks[key] = ""
                                }
                                listKey = ""
                                continue
                        }

                        if section == "vars" {
                                vars[key] = yamlUnq(val)
                                continue
                        }
                        if section == "tasks" {
                                if cur == nil {
                                        cur = &yamlTaskDraft{keys: map[string]string{}, blocks: map[string]string{}, indent: indent}
                                }
                                if key == "name" {
                                        // первый name — заголовок задачи; повторный внутри блока
                                        // модуля (systemd/name, dnf/name) — параметр модуля
                                        if cur.name == "" {
                                                cur.name = yamlUnq(val)
                                        } else {
                                                cur.keys[key] = yamlUnq(val)
                                        }
                                } else if key == "become" {
                                        cur.become = val == "true" || val == "yes"
                                } else {
                                        cur.keys[key] = yamlUnq(val)
                                }
                                // пустой заголовок модуля/параметра — возможно,
                                // дальше идёт список «- элемент»
                                listKey = key
                        }
                }
        }
        flush()
        return tasks, vars, warns
}

// applyTaskLine разбирает «- name: …» в одной строке.
func applyTaskLine(d *yamlTaskDraft, body string, indent int) {
        if i := strings.Index(body, ":"); i >= 0 {
                key := strings.TrimSpace(body[:i])
                val := strings.TrimSpace(body[i+1:])
                key = strings.TrimPrefix(key, "ansible.builtin.")
                if key == "name" {
                        if d.name == "" {
                                d.name = yamlUnq(val)
                        } else {
                                d.keys[key] = yamlUnq(val)
                        }
                } else if key == "become" {
                        d.become = val == "true" || val == "yes"
                } else {
                        d.keys[key] = yamlUnq(val)
                }
        }
}

// parseRaMarker разбирает параметры «# ra: type=… root=true …».
func parseRaMarker(d *yamlTaskDraft, body string) {
        for _, tok := range strings.Fields(body) {
                kv := strings.SplitN(tok, "=", 2)
                if len(kv) != 2 {
                        continue
                }
                switch kv[0] {
                case "type":
                        d.raType = kv[1]
                case "root":
                        d.raRoot = kv[1] == "true"
                case "run_if":
                        d.raRunIf = kv[1]
                case "action":
                        d.raAct = kv[1]
                case "timeout":
                        fmt.Sscanf(kv[1], "%d", &d.raTO)
                case "retry":
                        fmt.Sscanf(kv[1], "%d/%d", &d.raRetry[0], &d.raRetry[1])
                }
        }
}

// draftToTask превращает черновик задачи в PlaybookTask:
// сначала маркер «# ra:», затем стандартные модули ansible.
func draftToTask(d *yamlTaskDraft) (PlaybookTask, string) {
        var t PlaybookTask
        t.Name = d.name
        t.RunIf = d.raRunIf
        if d.raRoot || d.become {
                t.Root = true
        }
        if d.raTO > 0 {
                t.TimeoutSec = d.raTO
        }
        if d.raRetry[0] > 0 {
                t.AllowRetry = true
                t.RetryCount = d.raRetry[0]
                t.RetryDelaySec = d.raRetry[1]
        }
        val := func(k string) string { return d.keys[k] }

        if d.raType != "" {
                // точное восстановление из маркера RemoteAdmin
                t.Type = d.raType
                t.Action = d.raAct
                switch t.Type {
                case "command", "replace_with_cmds", "edit":
                        t.Source = d.blocks["shell"]
                        if t.Source == "" {
                                t.Source = val("shell")
                        }
                        if t.Type == "edit" {
                                t.Search = val("search")
                        }
                case "script":
                        t.Source = val("script")
                case "copy":
                        t.Source = val("copy")
                        t.Dest = val("dest")
                case "replace":
                        t.Dest = val("path")
                        if t.Dest == "" {
                                t.Dest = val("replace_path")
                        }
                        t.Search = val("regexp")
                        t.Replace = val("replace")
                case "service":
                        t.Source = val("name")
                        if t.Action == "" {
                                t.Action = val("state")
                                if ra := serviceStateRa(t.Action); ra != "" {
                                        t.Action = ra
                                }
                        }
                case "package":
                        t.Source = val("name")
                        st := val("state")
                        t.Action = map[string]string{"present": "install", "absent": "remove", "latest": "upgrade"}[st]
                        if t.Action == "" {
                                t.Action = d.raAct
                        }
                }
                if t.Type == "replace" && len(d.blocks["after"]) > 0 {
                        t.PostCommands = strings.Split(d.blocks["after"], "\n")
                }
                if t.Type == "command" && t.Source == "" {
                        t.Source = d.blocks["command"]
                }
                return t, ""
        }

        // стандартные модули ansible
        // NB: заголовок модуля может быть пустым («systemd:», «dnf:»),
        // поэтому распознаём по НАЛИЧИЮ ключа, а не по непустому значению.
        has := func(k string) bool { _, ok := d.keys[k]; return ok }
        hasB := func(k string) bool {
                if _, ok := d.blocks[k]; ok {
                        return true
                }
                return has(k)
        }
        switch {
        case hasB("shell") || hasB("command"):
                t.Type = "command"
                t.Source = d.blocks["shell"]
                if t.Source == "" {
                        t.Source = val("shell")
                }
                if t.Source == "" {
                        t.Source = d.blocks["command"]
                }
                if t.Source == "" {
                        t.Source = val("command")
                }
        case hasB("script"):
                t.Type = "script"
                t.Source = val("script")
                if t.Source == "" {
                        t.Source = d.blocks["script"]
                }
        case hasB("copy"):
                t.Type = "copy"
                t.Source = val("copy")
                t.Dest = val("dest")
        case hasB("replace"):
                t.Type = "replace"
                t.Dest = val("replace")
                t.Search = val("regexp")
                t.Replace = val("replace")
        case has("path") && (has("regexp") || d.blocks["regexp"] != ""):
                t.Type = "replace"
                t.Dest = val("path")
                t.Search = val("regexp")
                if t.Search == "" {
                        t.Search = d.blocks["regexp"]
                }
                t.Replace = val("replace")
                if t.Replace == "" {
                        t.Replace = d.blocks["replace"]
                }
        case hasB("systemd") || hasB("service"):
                t.Type = "service"
                t.Source = val("name")
                t.Action = val("state")
                if ra := serviceStateRa(t.Action); ra != "" {
                        t.Action = ra
                }
        case hasB("dnf") || hasB("yum") || hasB("package") || hasB("apt"):
                t.Type = "package"
                t.Source = val("name")
                st := val("state")
                t.Action = map[string]string{"present": "install", "absent": "remove", "latest": "upgrade"}[st]
                if t.Action == "" {
                        t.Action = "install"
                }
        default:
                if d.name == "" {
                        return t, ""
                }
                return t, "задача «" + d.name + "» — модуль не распознан, пропущена"
        }
        return t, ""
}

// ---------- диалоги ----------

// exportYAMLDialog сохраняет текущий плейбук в ansible YAML.
func (u *PlaybookUI) exportYAMLDialog() {
        if len(store.State.Playbook) == 0 {
                warnDialog(app.window, "Список задач пуст — экспортировать нечего")
                return
        }
        fn := fileChooserFiltered(app.window, "Сохранить плейбук как ansible YAML",
                gtk.FILE_CHOOSER_ACTION_SAVE, "playbook.yml", []string{"*.yml", "*.yaml"})
        if fn == "" {
                return
        }
        if !strings.HasSuffix(fn, ".yml") && !strings.HasSuffix(fn, ".yaml") {
                fn += ".yml"
        }
        if err := os.WriteFile(fn, []byte(exportPlaybookYAML(store.State.PlaybookName, store.State.Playbook, store.State.PlaybookVars)), 0644); err != nil {
                errDialog(app.window, "Не удалось сохранить файл: "+err.Error())
                return
        }
        logf("ok", "⤓ Плейбук экспортирован в ansible YAML: %s (%d задач)", fn, len(store.State.Playbook))
        infoDialog(app.window, fmt.Sprintf("Плейбук сохранён: %s\n\nФайл можно запустить: ansible-playbook %s\nили импортировать обратно через «Импорт YAML».", fn, fn))
}

// showYAMLPreview — предпросмотр ansible YAML текущего плейбука в диалоге
// (v1.22.0, дорожная карта P1): видно, что именно уйдёт при экспорте,
// ничего не записывая на диск.
func (u *PlaybookUI) showYAMLPreview() {
        if len(store.State.Playbook) == 0 {
                warnDialog(app.window, "Список задач пуст — предпросматривать нечего")
                return
        }
        yaml := exportPlaybookYAML(store.State.PlaybookName, store.State.Playbook, store.State.PlaybookVars)
        d, err := gtk.DialogNewWithButtons("Предпросмотр YAML", app.window, gtk.DIALOG_MODAL,
                []interface{}{"Закрыть", gtk.RESPONSE_CLOSE},
        )
        if err != nil || d == nil {
                return
        }
        defer d.Destroy()
        registerModal(d)
        d.SetDefaultSize(760, 560)
        box, _ := d.GetContentArea()
        box.SetMarginStart(10)
        box.SetMarginEnd(10)
        box.SetMarginTop(8)
        head := labelNew(fmt.Sprintf("ansible-playbook увидит %d задач(и). Это ровно то, что сохраняет «Экспорт YAML».",
                len(store.State.Playbook)))
        addClass(head, "ramuted")
        head.SetXAlign(0)
        head.SetLineWrap(true)
        box.PackStart(head, false, false, 4)
        tv, _ := gtk.TextViewNew()
        tv.SetEditable(false)
        tv.SetMonospace(true)
        tvSet(tv, 300)
        tvSetText(tv, yaml)
        sc := scrolled(tv, 0)
        sc.SetVExpand(true)
        box.PackStart(sc, true, true, 4)
        btnCopy := buttonNew("Скопировать всё")
        btnCopy.Connect("clicked", func() {
                if cb, err := gtk.ClipboardGet(gdk.SELECTION_CLIPBOARD); err == nil && cb != nil {
                        cb.SetText(yaml)
                        logf("ok", "📋 YAML скопирован в буфер обмена")
                }
        })
        box.PackStart(btnCopy, false, false, 4)
        box.ShowAll()
        d.Run()
}

// importYAMLDialog загружает задачи из ansible playbook.yml.
func (u *PlaybookUI) importYAMLDialog() {
        fn := fileChooserFiltered(app.window, "Открыть ansible playbook.yml",
                gtk.FILE_CHOOSER_ACTION_OPEN, "", []string{"*.yml", "*.yaml"})
        if fn == "" {
                return
        }
        data, err := os.ReadFile(fn)
        if err != nil {
                errDialog(app.window, "Не удалось прочитать файл: "+err.Error())
                return
        }
        tasks, vars, warns := importPlaybookYAML(string(data))
        if len(tasks) == 0 {
                msg := "В файле не найдено поддерживаемых задач.\n\nПоддерживаются модули: shell, command, script, copy,\nreplace, systemd, dnf/yum (+ «# ra:» маркеры RemoteAdmin)."
                if len(warns) > 0 {
                        msg += "\n\nЗамечания:\n" + strings.Join(warns, "\n")
                }
                warnDialog(app.window, msg)
                return
        }
        mode := "заменить текущий список задач"
        if len(store.State.Playbook) > 0 {
                if !confirmDialog(app.window, fmt.Sprintf("Найдено задач: %d (из %s).\n\n«Да» — %s,\n«Нет» — добавить в конец текущего списка (%d задач).",
                        len(tasks), fn, mode, len(store.State.Playbook))) {
                        mode = "добавить в конец"
                }
        }
        if strings.HasPrefix(mode, "заменить") {
                store.State.Playbook = tasks
        } else {
                store.State.Playbook = append(store.State.Playbook, tasks...)
        }
        if len(vars) > 0 {
                if store.State.PlaybookVars == nil {
                        store.State.PlaybookVars = map[string]string{}
                }
                for k, v := range vars {
                        store.State.PlaybookVars[k] = v
                }
        }
        _ = store.Save()
        u.refresh()
        logf("ok", "⤒ Импорт ansible YAML: %d задач (%s): %s", len(tasks), mode, fn)
        msg := fmt.Sprintf("Загружено задач: %d (%s).\nПроверьте список и нажмите «Проверить» перед запуском.", len(tasks), mode)
        if len(warns) > 0 {
                msg += "\n\nЗамечания:\n" + strings.Join(warns, "\n")
        }
        infoDialog(app.window, msg)
}
