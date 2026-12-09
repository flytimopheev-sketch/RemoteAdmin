package main

// mask_test.go — юнит-тесты маскирования паролей и секретов
// (v1.18.0, пункт 5): redactSecrets / maskOutput / подстановка секретов.

import (
        "strings"
        "testing"
)

func TestRedactAssignedPasswords(t *testing.T) {
        cases := []struct{ in, mustNot string }{
                {"mysqldump -u admin --password=hunter2 db", "hunter2"},
                {"PGPASSWORD=secret123 psql -h db", "secret123"},
                {"passwd:qwerty123 ssh -l user", "qwerty123"},
                {"пароль=СекретныйПароль123 smbclient", "СекретныйПароль123"},
                {"Authorization: token=ghp_abc123456789 curl", "ghp_abc123456789"},
        }
        for _, c := range cases {
                out := redactSecrets(c.in)
                if strings.Contains(out, c.mustNot) {
                        t.Errorf("redactSecrets(%q) = %q: значение не замаскировано", c.in, out)
                }
                if !strings.Contains(out, maskStr) {
                        t.Errorf("redactSecrets(%q) = %q: нет маски %s", c.in, out, maskStr)
                }
        }
}

func TestRedactStoredSecrets(t *testing.T) {
        if err := store.SecretSet("api-token", "tok_super_secret_999"); err != nil {
                t.Fatalf("SecretSet: %v", err)
        }
        defer store.SecretDelete("api-token")
        out := redactSecrets("GET /api Authorization: Bearer tok_super_secret_999")
        if strings.Contains(out, "tok_super_secret_999") {
                t.Fatalf("секрет из хранилища попал в вывод: %q", out)
        }
        // короткие значения (<3) не маскируются — ложные срабатывания
        if err := store.SecretSet("short", "ab"); err != nil {
                t.Fatalf("SecretSet: %v", err)
        }
        defer store.SecretDelete("short")
        out = redactSecrets("id=ab и ab")
        if !strings.Contains(out, "id=ab") || !strings.Contains(out, " и ab") {
                t.Fatalf("короткое значение не должно маскироваться: %q", out)
        }
}

func TestMaskOutputStorePasswords(t *testing.T) {
        store.SetPassword("MainSSH-Password-7")
        defer store.SetPassword("")
        out := maskOutput("sshpass -p MainSSH-Password-7 ssh admin@10.0.0.5")
        if strings.Contains(out, "MainSSH-Password-7") {
                t.Fatalf("SSH-пароль попал в вывод: %q", out)
        }
        // пустые пароли не должны портить текст
        out = maskOutput("обычная команда uptime")
        if out != "обычная команда uptime" {
                t.Fatalf("текст без секретов изменился: %q", out)
        }
}

func TestRedactEmpty(t *testing.T) {
        if redactSecrets("") != "" {
                t.Fatalf("пустая строка должна остаться пустой")
        }
}

func TestExpandSecretRefs(t *testing.T) {
        if err := store.SecretSet("dbpass", "db_pass_value_123"); err != nil {
                t.Fatalf("SecretSet: %v", err)
        }
        defer store.SecretDelete("dbpass")
        got := store.expandSecretRefs("10.0.0.1", "mysql --password={{ secret:dbpass }}")
        if got != "mysql --password=db_pass_value_123" {
                t.Fatalf("получено %q", got)
        }
        // несуществующий секрет → маска
        got = store.expandSecretRefs("10.0.0.1", "use {{ secret:нет_такого }}")
        if strings.Contains(got, "нет_такого") || got != "use ***" {
                t.Fatalf("неизвестный секрет должен заменяться на ***: %q", got)
        }
        // текст без маркера не трогается
        if got := store.expandSecretRefs("10.0.0.1", "uptime"); got != "uptime" {
                t.Fatalf("текст без {{ secret: }} изменился: %q", got)
        }
}

func TestSecretNameValid(t *testing.T) {
        if secretNameValid("") || secretNameValid("bad name") || secretNameValid("{{x}}") {
                t.Fatalf("плохие имена не должны проходить")
        }
        if !secretNameValid("api-token_1") {
                t.Fatalf("хорошее имя не прошло")
        }
}
