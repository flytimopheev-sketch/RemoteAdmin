package main

// autotest_ssh.go — minimal in-process SSH server for --autotest.
// Supports: password & keyboard-interactive auth, "exec" requests (including
// the app's `su - root -c '…'` escalation form) and the "sftp" subsystem
// (via github.com/pkg/sftp request server). This lets the whole app stack be
// tested end-to-end without an external SSH host.

import (
        "crypto/ed25519"
        crand "crypto/rand"
        "fmt"
        "io"
        mrand "math/rand"
        "net"
        "os"
        "os/exec"
        "strings"
        "sync"
        "sync/atomic"
        "time"

        "github.com/pkg/sftp"
        "golang.org/x/crypto/ssh"
)

type fakeSSHServer struct {
        ln     net.Listener
        port   int
        config *ssh.ServerConfig
        closed chan struct{}

        // x11Bytes — сколько байт прошло через X11-мост (для e2e-теста
        // X11-форвардинга: соединение установлено, если байты ходят).
        x11Bytes int64
}

// X11Bytes — суммарный объём данных, прошедший через X11-мосты сервера.
func (s *fakeSSHServer) X11Bytes() int64 { return atomic.LoadInt64(&s.x11Bytes) }

// startFakeSSHServer listens on a random port.
func startFakeSSHServer(user, pass string) (*fakeSSHServer, error) {
        return startFakeSSHServerOn("127.0.0.1:0", user, pass)
}

// startFakeSSHServerOn listens on the given address.
func startFakeSSHServerOn(addr, user, pass string) (*fakeSSHServer, error) {
        // host key
        _, priv, err := ed25519.GenerateKey(crand.Reader)
        if err != nil {
                return nil, err
        }
        signer, err := ssh.NewSignerFromKey(priv)
        if err != nil {
                return nil, err
        }

        accept := func(conn ssh.ConnMetadata, candidate string) bool {
                if user == "*" { // demo mode: accept anything
                        return true
                }
                return conn.User() == user && candidate == pass
        }

        cfg := &ssh.ServerConfig{
                PasswordCallback: func(conn ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
                        if accept(conn, string(password)) {
                                return &ssh.Permissions{}, nil
                        }
                        return nil, fmt.Errorf("отказ в доступе для %q", conn.User())
                },
                KeyboardInteractiveCallback: func(conn ssh.ConnMetadata, client ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
                        ans, err := client(conn.User(), "autotest", []string{"Пароль:"}, []bool{false})
                        if err != nil {
                                return nil, err
                        }
                        if len(ans) > 0 && accept(conn, ans[0]) {
                                return &ssh.Permissions{}, nil
                        }
                        return nil, fmt.Errorf("отказ в доступе для %q", conn.User())
                },
        }
        cfg.AddHostKey(signer)

        ln, err := net.Listen("tcp", addr)
        if err != nil {
                return nil, err
        }
        s := &fakeSSHServer{ln: ln, port: ln.Addr().(*net.TCPAddr).Port, config: cfg, closed: make(chan struct{})}
        go s.serve()
        return s, nil
}

func (s *fakeSSHServer) Close() {
        close(s.closed)
        _ = s.ln.Close()
}

func (s *fakeSSHServer) serve() {
        for {
                c, err := s.ln.Accept()
                if err != nil {
                        return
                }
                go s.handleConn(c)
        }
}

func (s *fakeSSHServer) handleConn(c net.Conn) {
        defer c.Close()
        sconn, chans, reqs, err := ssh.NewServerConn(c, s.config)
        if err != nil {
                return
        }
        defer sconn.Close()
        go ssh.DiscardRequests(reqs)
        for newCh := range chans {
                if newCh.ChannelType() != "session" {
                        _ = newCh.Reject(ssh.UnknownChannelType, "unsupported")
                        continue
                }
                ch, chReqs, _ := newCh.Accept()
                go s.handleSession(sconn, ch, chReqs)
        }
}

func (s *fakeSSHServer) handleSession(sconn *ssh.ServerConn, ch ssh.Channel, reqs <-chan *ssh.Request) {
        // x11Display — DISPLAY, назначенный по "x11-req" (v1.21.0: поддержка
        // X11-форвардинга в демо-сервере для e2e-теста кнопки «Принтеры»).
        // Работает как у настоящего sshd: слушаем TCP 6000+N, каждое
        // подключение X-клиента открывает канал "x11" КЛИЕНТУ и мостится в
        // него; переменная DISPLAY подставляется в окружение команды.
        x11Display := ""
        x11Stop := func() {}
        defer func() {
                x11Stop()
                ch.Close()
        }()
        for req := range reqs {
                switch req.Type {
                case "x11-req":
                        var p struct {
                                SingleConnection bool
                                AuthProtocol     string
                                AuthCookie       string
                                ScreenNumber     uint32
                        }
                        _ = ssh.Unmarshal(req.Payload, &p)
                        disp, stop := s.startFakeX11(sconn)
                        if disp != "" {
                                x11Display = disp
                                x11Stop = stop
                                _ = req.Reply(true, nil)
                        } else {
                                _ = req.Reply(false, nil)
                        }
                case "exec":
                        var p struct{ Command string }
                        _ = ssh.Unmarshal(req.Payload, &p)
                        _ = req.Reply(true, nil)
                        s.runCommand(ch, p.Command, x11Display)
                        // real sshd keeps the session channel open until the client closes
                        // its write side (stdin EOF); closing early races with the client's
                        // stdin copy and loses output.
                        _, _ = io.Copy(io.Discard, ch)
                        time.Sleep(40 * time.Millisecond)
                        return
                case "subsystem":
                        var p struct{ Name string }
                        _ = ssh.Unmarshal(req.Payload, &p)
                        if p.Name == "sftp" {
                                _ = req.Reply(true, nil)
                                srv, err := sftp.NewServer(ch)
                                if err == nil {
                                        _ = srv.Serve() // serves the real FS; tests use /tmp only
                                }
                                return
                        }
                        _ = req.Reply(false, nil)
                case "shell":
                        // interactive shell (демо-режим и локальные тесты):
                        // /bin/sh -i c stdin/stdout поверх канала.
                        _ = req.Reply(true, nil)
                        sc := exec.Command("/bin/sh", "-i")
                        if x11Display != "" {
                                sc.Env = append(os.Environ(), "DISPLAY="+x11Display)
                        }
                        sin, _ := sc.StdinPipe()
                        sc.Stdout = ch
                        sc.Stderr = ch.Stderr()
                        if sc.Start() == nil {
                                go func() {
                                        _, _ = io.Copy(sin, ch)
                                        _ = sin.Close()
                                }()
                                go func() {
                                        _ = sc.Wait()
                                        _ = ch.CloseWrite()
                                }()
                        }
                case "pty-req", "env":
                        _ = req.Reply(true, nil)
                default:
                        if req.WantReply {
                                _ = req.Reply(false, nil)
                        }
                }
        }
}

// runCommand executes a command like a real shell would. The app's root
// escalation form `su - root -c 'CMD'` (and the «Принтеры» form
// `su root -c "CMD"`) is unwrapped and run directly (the fake server has
// no real root; escalation logic itself is what we verify).
// x11Display — DISPLAY from "x11-req" (real sshd injects it into the
// session env); empty means nothing to inject.
func (s *fakeSSHServer) runCommand(ch ssh.Channel, cmd, x11Display string) {
        dbg := os.Getenv("RA_DEBUG_SSH") != ""
        if dbg {
                fmt.Printf("[fake-ssh] exec %q (display=%q)\n", cmd, x11Display)
        }
        code := 0
        if inner, ok := unwrapSuRoot(cmd); ok {
                cmd = inner
                if dbg {
                        fmt.Printf("[fake-ssh] su unwrapped → %q\n", cmd)
                }
        }
        if strings.HasPrefix(cmd, "exit ") {
                fmt.Sscanf(strings.TrimSpace(cmd[5:]), "%d", &code)
        } else {
                c := exec.Command("/bin/sh", "-c", cmd)
                if x11Display != "" {
                        c.Env = append(os.Environ(), "DISPLAY="+x11Display)
                }
                c.Stdout = ch
                c.Stderr = ch.Stderr()
                if err := c.Run(); err != nil {
                        if ee, ok := err.(*exec.ExitError); ok {
                                code = ee.ExitCode()
                        } else {
                                fmt.Fprintf(ch.Stderr(), "exec: %v\n", err)
                                code = 127
                        }
                }
        }
        if dbg {
                fmt.Printf("[fake-ssh] exit=%d\n", code)
        }
        _, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{uint32(code)}))
        _ = ch.CloseWrite()
}

// unwrapSuRoot распознаёт `su - root -c 'CMD'` и `su root -c "CMD"`
// (второй вид — кнопка «Принтеры»: двойные кавычки нужны, чтобы
// $DISPLAY/$HOME раскрыла оболочка ПОЛЬЗОВАТЕЛЯ до su) и возвращает CMD.
func unwrapSuRoot(cmd string) (string, bool) {
        rest, ok := trimAnyPrefix(cmd, "su - root -c ", "su root -c ")
        if !ok {
                return "", false
        }
        rest = strings.TrimSpace(rest)
        if len(rest) >= 2 && strings.HasPrefix(rest, "'") && strings.HasSuffix(rest, "'") {
                rest = rest[1 : len(rest)-1]
                rest = strings.ReplaceAll(rest, `'\''`, `'`)
                return rest, true
        }
        if len(rest) >= 2 && strings.HasPrefix(rest, `"`) && strings.HasSuffix(rest, `"`) {
                rest = rest[1 : len(rest)-1]
                rest = strings.ReplaceAll(rest, `\"`, `"`)
                rest = strings.ReplaceAll(rest, `\\`, `\`)
                return rest, true
        }
        return rest, true
}

// trimAnyPrefix возвращает хвост s после первого совпавшего префикса.
func trimAnyPrefix(s string, prefixes ...string) (string, bool) {
        for _, p := range prefixes {
                if strings.HasPrefix(s, p) {
                        return s[len(p):], true
                }
        }
        return "", false
}

// startFakeX11 поднимает «дисплей» демо-сервера: TCP 127.0.0.1:6000+N.
// Каждое подключение X-клиента мостится в канал "x11", открытый КЛИЕНТУ
// (клиент пробрасывает его на свой локальный X-сервер) — так же, как это
// делает настоящий sshd с X11Forwarding yes. Возвращает строку DISPLAY и
// функцию остановки слушателя.
func (s *fakeSSHServer) startFakeX11(sconn *ssh.ServerConn) (string, func()) {
        for i := 0; i < 24; i++ {
                n := 100 + mrand.Intn(380)
                ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", 6000+n))
                if err != nil {
                        continue
                }
                closed := make(chan struct{})
                go func() {
                        for {
                                c, err := ln.Accept()
                                if err != nil {
                                        return
                                }
                                go s.bridgeX11(sconn, c)
                        }
                }()
                return fmt.Sprintf("127.0.0.1:%d", n), func() {
                        close(closed)
                        _ = ln.Close()
                }
        }
        return "", func() {}
}

// bridgeX11 соединяет TCP-подключение X-клиента с новым каналом "x11"
// в сторону клиента (payload — originator, как в RFC 4254 §7.2).
func (s *fakeSSHServer) bridgeX11(sconn *ssh.ServerConn, c net.Conn) {
        ch, _, err := sconn.OpenChannel("x11", ssh.Marshal(struct {
                OAddr string
                OPort uint32
        }{"127.0.0.1", 0}))
        if err != nil {
                _ = c.Close()
                return
        }
        var wg sync.WaitGroup
        wg.Add(2)
        go func() {
                defer wg.Done()
                copyCounting(ch, c, &s.x11Bytes)
                _ = ch.Close()
        }()
        go func() {
                defer wg.Done()
                copyCounting(c, ch, &s.x11Bytes)
                _ = c.Close()
        }()
        wg.Wait()
        _ = ch.Close()
        _ = c.Close()
}

// copyCounting — io.Copy с подсчётом байтов (проверка, что через мост
// действительно ходят данные).
func copyCounting(dst io.Writer, src io.Reader, counter *int64) {
        buf := make([]byte, 32*1024)
        for {
                n, rerr := src.Read(buf)
                if n > 0 {
                        atomic.AddInt64(counter, int64(n))
                        if _, werr := dst.Write(buf[:n]); werr != nil {
                                return
                        }
                }
                if rerr != nil {
                        return
                }
        }
}

// waitPortReadable waits until TCP connect to addr succeeds (test helper).
func waitPortReadable(addr string, d time.Duration) bool {
        deadline := time.Now().Add(d)
        for time.Now().Before(deadline) {
                c, err := net.DialTimeout("tcp", addr, 300*time.Millisecond)
                if err == nil {
                        _ = c.Close()
                        return true
                }
                time.Sleep(80 * time.Millisecond)
        }
        return false
}

var _ = os.Getenv
