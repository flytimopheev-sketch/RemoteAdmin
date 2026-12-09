package main

// runner_engine_test.go — юнит-тесты движка выполнения плейбуков
// (v1.18.0, пункт 5): политики ошибок, таймауты/повторы, переменные,
// остановка. Реального SSH нет — выполнение задачи подменяется
// фальшивым «сервером» через testExecHook. Дополнительно гоняются
// конкурентные ветки (для `go test -race` в CI).

import (
        "strings"
        "sync"
        "testing"
        "time"

        "golang.org/x/crypto/ssh"
)

// hookWith — обёртка фальшивого «выполнения» в сигнатуру testExecHook.
func hookWith(f func(ip string) TaskResult) func(*RunSession, *ssh.Client, string, PlaybookTask, SSHCreds) TaskResult {
        return func(s *RunSession, cl *ssh.Client, ip string, raw PlaybookTask, creds SSHCreds) TaskResult {
                return f(ip)
        }
}

func TestRunIfAllows(t *testing.T) {
        cases := []struct {
                v       string
                prevErr bool
                prevRC  int
                want    bool
        }{
                {"", false, 0, true},
                {"always", true, 1, true},
                {"on_success", false, 0, true},
                {"on_success", true, 1, false},
                {"on_failure", true, 1, true},
                {"on_failure", false, 0, false},
                {"rc:0", false, 0, true},
                {"rc:0", false, 3, false},
                {"rc:2", false, 2, true},
                {"rc:2", true, 2, true}, // prevErr корректирует только rc=0 → rc остаётся 2
                {"rc:1", true, 0, true},
                {"мусор", false, 0, true}, // неизвестное условие не блокирует
                {"rc:xx", false, 0, true}, // нечисловой код — не блокирует
        }
        for _, c := range cases {
                if got := runIfAllows(c.v, c.prevErr, c.prevRC); got != c.want {
                        t.Errorf("runIfAllows(%q, %v, %d) = %v, ожидалось %v", c.v, c.prevErr, c.prevRC, got, c.want)
                }
        }
}

func TestEffectiveErrPolicy(t *testing.T) {
        st := &State{}
        if got := st.effectiveErrPolicy(); got != "stop" {
                t.Fatalf("по умолчанию ожидалось stop, получено %s", got)
        }
        st.PlaybookContinueOnError = true
        if got := st.effectiveErrPolicy(); got != "continue" {
                t.Fatalf("continue-on-error → continue, получено %s", got)
        }
        st.PlaybookErrPolicy = "ask"
        if got := st.effectiveErrPolicy(); got != "ask" {
                t.Fatalf("явная политика имеет приоритет, получено %s", got)
        }
}

func TestEffectiveParallel(t *testing.T) {
        st := &State{}
        if got := st.effectiveParallel(); got != 8 {
                t.Fatalf("по умолчанию 8, получено %d", got)
        }
        st.Settings.MaxParallel = 3
        if got := st.effectiveParallel(); got != 3 {
                t.Fatalf("MaxParallel=3 → 3, получено %d", got)
        }
        st.PlaybookParallel = 5
        if got := st.effectiveParallel(); got != 5 {
                t.Fatalf("PlaybookParallel имеет приоритет, получено %d", got)
        }
}

func TestApplySessionVars(t *testing.T) {
        in := PlaybookTask{
                Type:   "command",
                Source: "ping -c 2 {{host}} ; cp {{host}} {{ host }}.bak",
                Dest:   "/var/log/{{ host }}/",
        }
        out := applySessionVars(in, map[string]string{"host": "10.1.1.1"})
        if strings.Contains(out.Source, "{{host}}") || strings.Contains(out.Source, "{{ host }}") {
                t.Fatalf("переменные не подставились: %q", out.Source)
        }
        if !strings.Contains(out.Dest, "/var/log/10.1.1.1/") {
                t.Fatalf("Dest: %q", out.Dest)
        }
        // незаданные переменные остаются как есть
        out2 := applySessionVars(in, map[string]string{"other": "x"})
        if !strings.Contains(out2.Source, "{{host}}") {
                t.Fatalf("незаданные переменные не должны трогаться: %q", out2.Source)
        }
}

func TestBuildRunSession(t *testing.T) {
        tasks := []PlaybookTask{
                {Type: "command", Source: "uptime", Name: "Аптайм"},
                {Type: "command", Source: "who", Root: true},
        }
        s := buildRunSession([]string{"10.0.0.1", "10.0.0.2"}, tasks, "тест", nil)
        if len(s.Hosts) != 2 || len(s.Tasks) != 2 {
                t.Fatalf("hosts=%d tasks=%d", len(s.Hosts), len(s.Tasks))
        }
        // на 2 хостах × 2 задачи — 4 записи «В очереди»
        if len(s.Results) != 4 {
                t.Fatalf("results=%d, ожидалось 4", len(s.Results))
        }
        for _, r := range s.Results {
                if r.Status != StQueued {
                        t.Fatalf("статус старта: %q", r.Status)
                }
        }
        if s.RootMode != "su (root)" {
                t.Fatalf("root-задача не установила RootMode: %q", s.RootMode)
        }
        if s.ErrPolicy == "" {
                t.Fatalf("ErrPolicy пуст")
        }
        // копия, а не ссылка на слайс входных задач
        s.Tasks[0].Source = "изменено"
        if tasks[0].Source == "изменено" {
                t.Fatalf("Tasks не скопирован")
        }
}

func TestExecTaskWithRetriesDisabled(t *testing.T) {
        orig := testExecHook
        defer func() { testExecHook = orig }()
        testExecHook = hookWith(func(ip string) TaskResult {
                return TaskResult{Host: ip, TaskIdx: 0, Status: StError, Err: "connection refused"}
        })
        s := buildRunSession([]string{"10.9.9.9"}, []PlaybookTask{{Type: "command", Source: "uptime"}}, "t", nil)
        raw := PlaybookTask{Type: "command", Source: "uptime"} // AllowRetry = false
        res := s.execTaskWithRetries(nil, "10.9.9.9", raw, SSHCreds{})
        if res.Status != StError || res.Attempt != 1 {
                t.Fatalf("без AllowRetry: status=%q attempt=%d", res.Status, res.Attempt)
        }
}

func TestExecTaskWithRetriesUntilSuccess(t *testing.T) {
        orig := testExecHook
        defer func() { testExecHook = orig }()
        attempts := 0
        testExecHook = hookWith(func(ip string) TaskResult {
                attempts++
                if attempts < 3 {
                        return TaskResult{Host: ip, TaskIdx: 0, Status: StError, Err: "timeout"}
                }
                return TaskResult{Host: ip, TaskIdx: 0, Status: StSuccess, RC: 0}
        })
        s := buildRunSession([]string{"10.9.9.9"}, []PlaybookTask{{Type: "command", Source: "uptime"}}, "t", nil)
        raw := PlaybookTask{Type: "command", Source: "uptime", AllowRetry: true, RetryCount: 3, RetryDelaySec: 1}
        res := s.execTaskWithRetries(nil, "10.9.9.9", raw, SSHCreds{})
        if res.Status != StSuccess {
                t.Fatalf("ожидался успех после повторов, получено %q (%s)", res.Status, res.Err)
        }
        if res.Attempt != 3 {
                t.Fatalf("attempt=%d, ожидалось 3", res.Attempt)
        }
}

func TestExecTaskWithRetriesExhausted(t *testing.T) {
        orig := testExecHook
        defer func() { testExecHook = orig }()
        testExecHook = hookWith(func(ip string) TaskResult {
                return TaskResult{Host: ip, TaskIdx: 0, Status: StError, Err: "perm error"}
        })
        s := buildRunSession([]string{"10.9.9.9"}, []PlaybookTask{{Type: "command", Source: "uptime"}}, "t", nil)
        raw := PlaybookTask{Type: "command", Source: "uptime", AllowRetry: true, RetryCount: 2, RetryDelaySec: 1}
        res := s.execTaskWithRetries(nil, "10.9.9.9", raw, SSHCreds{})
        if res.Status != StError || res.Attempt != 3 { // 1 старт + 2 повтора
                t.Fatalf("исчерпание повторов: status=%q attempt=%d", res.Status, res.Attempt)
        }
}

func TestExecTaskWithRetriesCancel(t *testing.T) {
        orig := testExecHook
        defer func() { testExecHook = orig }()
        testExecHook = hookWith(func(ip string) TaskResult {
                return TaskResult{Host: ip, TaskIdx: 0, Status: StError, Err: "hang"}
        })
        s := buildRunSession([]string{"10.9.9.9"}, []PlaybookTask{{Type: "command", Source: "uptime"}}, "t", nil)
        raw := PlaybookTask{Type: "command", Source: "uptime", AllowRetry: true, RetryCount: 5, RetryDelaySec: 3}
        go func() {
                time.Sleep(300 * time.Millisecond)
                s.cancelFlag.Store(true)
        }()
        start := time.Now()
        res := s.execTaskWithRetries(nil, "10.9.9.9", raw, SSHCreds{})
        if res.Status != StCancelled {
                t.Fatalf("ожидалась отмена, получено %q (%s)", res.Status, res.Err)
        }
        if elapsed := time.Since(start); elapsed > 2*time.Second {
                t.Fatalf("отмена не ускорила ожидание: %v", elapsed)
        }
}

func TestExecTaskSuccessNoRetry(t *testing.T) {
        orig := testExecHook
        defer func() { testExecHook = orig }()
        testExecHook = hookWith(func(ip string) TaskResult {
                return TaskResult{Host: ip, TaskIdx: 0, Status: StSuccess, RC: 0}
        })
        s := buildRunSession([]string{"10.9.9.9"}, []PlaybookTask{{Type: "command", Source: "uptime"}}, "t", nil)
        raw := PlaybookTask{Type: "command", Source: "uptime", AllowRetry: true, RetryCount: 3, RetryDelaySec: 1}
        res := s.execTaskWithRetries(nil, "10.9.9.9", raw, SSHCreds{})
        if res.Status != StSuccess || res.Attempt != 1 {
                t.Fatalf("успех с первого раза: status=%q attempt=%d", res.Status, res.Attempt)
        }
}

// TestSessionResultsConcurrent — пары «хост—задача» пишутся из параллельных
// горутин (как в реальном запуске); проверяем под -race, что гонок нет.
func TestSessionResultsConcurrent(t *testing.T) {
        s := buildRunSession([]string{"10.0.0.1", "10.0.0.2", "10.0.0.3"},
                []PlaybookTask{{Type: "command", Source: "uptime"}, {Type: "command", Source: "who"}}, "race", nil)
        var wg sync.WaitGroup
        for _, ip := range s.Hosts {
                for idx := 0; idx < 2; idx++ {
                        wg.Add(1)
                        go func(host string, i int) {
                                defer wg.Done()
                                s.setResult(host, i, TaskResult{Host: host, TaskIdx: i, Status: StSuccess, RC: 0})
                        }(ip, idx)
                }
        }
        wg.Wait()
        done := 0
        for _, r := range s.Results {
                if r.Status == StSuccess {
                        done++
                }
        }
        if done != 6 {
                t.Fatalf("успешных пар %d, ожидалось 6", done)
        }
}
