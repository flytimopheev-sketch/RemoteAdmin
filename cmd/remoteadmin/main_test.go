package main

// main_test.go — общий вход для юнит-тестов чистой логики (v1.18.0).
//
// Тесты не требуют GUI: GTK-код не инициализируется, а хранилище
// создаётся во временном каталоге через XDG_CONFIG_HOME, поэтому
// тесты не трогают ~/.config/RemoteAdmin реального пользователя.

import (
	"fmt"
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "ra-test-cfg")
	if err != nil {
		fmt.Fprintln(os.Stderr, "tmpdir:", err)
		os.Exit(1)
	}
	os.Setenv("XDG_CONFIG_HOME", dir)
	if err := initStateStore(); err != nil {
		fmt.Fprintln(os.Stderr, "initStateStore:", err)
		os.Exit(1)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}
