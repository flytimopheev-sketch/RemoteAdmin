package main

// x11_test.go — проверки X11-форвардинга кнопки «Принтеры» (v1.21.0):
// разбор DISPLAY, разбор su-команды с двойными кавычками и ПОЛНЫЙ
// end-to-end: демо-SSH-сервер с "x11-req" → мост "x11"-каналов →
// локальный Xvfb → настоящий X-клиент (xclock/xeyes) рисует окно.

import (
        "fmt"
        "os"
        "os/exec"
        "path/filepath"
        "strings"
        "testing"
        "time"
)

func TestXDisplayAddrs(t *testing.T) {
        cases := []struct {
                in       string
                unix     string
                tcp      string
                wantFail bool
        }{
                {in: ":0", unix: "/tmp/.X11-unix/X0", tcp: "127.0.0.1:6000"},
                {in: ":10.0", unix: "/tmp/.X11-unix/X10", tcp: "127.0.0.1:6010"},
                {in: ":77", unix: "/tmp/.X11-unix/X77", tcp: "127.0.0.1:6077"},
                {in: "localhost:10.0", tcp: "127.0.0.1:6010"},
                {in: "127.0.0.1:5", tcp: "127.0.0.1:6005"},
                {in: "host.example:3", tcp: "host.example:6003"},
                {in: "", wantFail: true},
                {in: "abc", wantFail: true},
                {in: ":abc", wantFail: true},
                {in: ":-1", wantFail: true},
        }
        for _, c := range cases {
                unix, tcp, err := xDisplayAddrs(c.in)
                if c.wantFail {
                        if err == nil {
                                t.Errorf("xDisplayAddrs(%q) должен вернуть ошибку, получили %q/%q", c.in, unix, tcp)
                        }
                        continue
                }
                if err != nil {
                        t.Errorf("xDisplayAddrs(%q): %v", c.in, err)
                        continue
                }
                if unix != c.unix || tcp != c.tcp {
                        t.Errorf("xDisplayAddrs(%q) = (%q, %q), ждали (%q, %q)", c.in, unix, tcp, c.unix, c.tcp)
                }
        }
}

func TestPrinterRemoteCommand(t *testing.T) {
        cmd := printerRemoteCommand("system-config-printer", false)
        for _, part := range []string{`env DISPLAY="$DISPLAY"`, `XAUTHORITY="$HOME/.Xauthority"`, "system-config-printer"} {
                if !strings.Contains(cmd, part) {
                        t.Errorf("printerRemoteCommand(false) = %q, нет %q", cmd, part)
                }
        }
        rcmd := printerRemoteCommand("system-config-printer", true)
        if !strings.HasPrefix(rcmd, `su root -c "`) || !strings.HasSuffix(rcmd, `"`) {
                t.Errorf("printerRemoteCommand(true) = %q — нет обёртки su root -c \"…\"", rcmd)
        }
        if !strings.Contains(rcmd, `env DISPLAY=\"$DISPLAY\"`) {
                t.Errorf("printerRemoteCommand(true) = %q — внутренние кавычки должны быть экранированы для оболочки пользователя", rcmd)
        }
}

func TestUnwrapSuRootDoubleQuoted(t *testing.T) {
        // классический вид: su - root -c 'CMD' (одинарные кавычки)
        inner, ok := unwrapSuRoot(`su - root -c 'reboot now'`)
        if !ok || inner != "reboot now" {
                t.Fatalf("unwrapSuRoot(su - root) = %q, %v", inner, ok)
        }
        // вид «Принтеров»: su root -c "…" с экранированными кавычками
        cmd := `su root -c "env DISPLAY=\"$DISPLAY\" XAUTHORITY=\"$HOME/.Xauthority\" system-config-printer"`
        inner, ok = unwrapSuRoot(cmd)
        want := `env DISPLAY="$DISPLAY" XAUTHORITY="$HOME/.Xauthority" system-config-printer`
        if !ok || inner != want {
                t.Fatalf("unwrapSuRoot(su root, double) = %q, %v; ждали %q", inner, ok, want)
        }
        // старый вид не ломается (регресс остальных тестов/задач)
        inner, ok = unwrapSuRoot(`su - root -c 'echo A'\''B'`)
        if !ok || inner != "echo A'B" {
                t.Errorf("unwrapSuRoot(escaped quote) = %q, %v", inner, ok)
        }
}

// x11TestClient ищет локальный X-клиент для e2e (на CI его нет — тест SKIP).
func x11TestClient(t *testing.T) string {
        cands := []string{
                "/usr/bin/xclock", "/usr/bin/xeyes", "/usr/bin/xlogo",
                filepath.Join(os.Getenv("HOME"), "gtkroot/usr/bin/xclock"),
                filepath.Join(os.Getenv("HOME"), "gtkroot/usr/bin/xeyes"),
                filepath.Join(os.Getenv("HOME"), "gtkroot/usr/bin/xlogo"),
        }
        for _, c := range cands {
                if fi, err := os.Stat(c); err == nil && !fi.IsDir() {
                        return c
                }
        }
        t.Skip("нет X-клиента (xclock/xeyes/xlogo) — e2e-проверка X11-форвардинга выполняется только на машине с X11")
        return ""
}

// startE2EXvfb поднимает Xvfb на свободном дисплее и возвращает «:N».
func startE2EXvfb(t *testing.T) string {
        if _, err := exec.LookPath("Xvfb"); err != nil {
                t.Skip("нет Xvfb — e2e-проверка X11-форвардинга пропущена")
        }
        for n := 60; n < 80; n++ {
                lock := fmt.Sprintf("/tmp/.X%d-lock", n)
                if _, err := os.Stat(lock); err == nil {
                        continue
                }
                cmd := exec.Command("Xvfb", fmt.Sprintf(":%d", n), "-screen", "0", "800x600x24", "-nolisten", "tcp")
                if err := cmd.Start(); err != nil {
                        continue
                }
                disp := fmt.Sprintf(":%d", n)
                // ждём появления unix-сокета дисплея
                deadline := time.Now().Add(6 * time.Second)
                ok := false
                for time.Now().Before(deadline) {
                        if _, err := os.Stat(fmt.Sprintf("/tmp/.X11-unix/X%d", n)); err == nil {
                                ok = true
                                break
                        }
                        if cmd.ProcessState != nil {
                                break
                        }
                        time.Sleep(80 * time.Millisecond)
                }
                if ok {
                        t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
                        return disp
                }
                _ = cmd.Process.Kill()
                _ = cmd.Wait()
        }
        t.Skip("не удалось запустить Xvfb на свободном дисплее")
        return ""
}

// TestX11ForwardingE2E — полный прогон X11-форвардинга: клиент программы
// подключается к демо-SSH-серверу, запрашивает "x11-req", запускает
// НАСТОЯЩИЙ X-клиент; его соединение мостится через SSH-канал "x11" на
// локальный Xvfb — окно должно открыться и через мост должны пройти байты.
func TestX11ForwardingE2E(t *testing.T) {
        client := x11TestClient(t)
        disp := startE2EXvfb(t)
        oldDisp := os.Getenv("DISPLAY")
        os.Setenv("DISPLAY", disp)
        defer os.Setenv("DISPLAY", oldDisp)

        // Connect() трогает хранилище и known_hosts — инициализируем их в
        // изолированном HOME (как это делает программа при старте)
        t.Setenv("HOME", t.TempDir())
        if err := initStateStore(); err != nil {
                t.Fatalf("initStateStore: %v", err)
        }
        initKnownHosts()

        srv, err := startFakeSSHServer("*", "")
        if err != nil {
                t.Fatalf("fake ssh: %v", err)
        }
        defer srv.Close()

        cl, err := Connect(SSHCreds{
                Host: "127.0.0.1", Port: srv.port,
                User: "e2e", Password: "e2e-pass",
                StrictKey: "no", TimeoutSec: 5,
        })
        if err != nil {
                t.Fatalf("Connect: %v", err)
        }
        defer cl.Close()

        // команда как у кнопки «Принтеры»: env с DISPLAY/XAUTHORITY
        // раскрывает удалённая оболочка; X-клиент живёт 2 с, потом завершается
        app := fmt.Sprintf("%s 2>&1", client)
        cmd := printerRemoteCommand(app, false)
        full := fmt.Sprintf(`(%s) & XP=$!; sleep 2; kill $XP 2>/dev/null; wait $XP 2>/dev/null; echo E2E_X11_DONE`, cmd)
        out, err := execX11Command(cl, full, 90)
        if err != nil {
                t.Fatalf("execX11Command: %v (out=%q)", err, out)
        }
        if !strings.Contains(out, "E2E_X11_DONE") {
                t.Fatalf("команда не завершилась штатно: out=%q", out)
        }
        if strings.Contains(out, "Can't open display") || strings.Contains(out, "cannot connect") {
                t.Fatalf("X-клиент не смог открыть дисплей через мост: out=%q", out)
        }
        if n := srv.X11Bytes(); n == 0 {
                t.Fatalf("через X11-мост не прошло ни одного байта (out=%q)", out)
        }
        t.Logf("X11 e2e OK: через мост прошло %d байт, вывод: %.200q", srv.X11Bytes(), out)
}
