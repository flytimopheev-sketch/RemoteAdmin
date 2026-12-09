package main

// state_email_test.go — юнит-тесты хранилища и SMTP-пароля (v1.18.0):
// шифрование при сохранении, поведение при сбое расшифровки
// (корень жалобы «AUTH: сервер отклонил логин/пароль»), smtpPassReady.

import (
        "os"
        "strings"
        "testing"
)

func TestEmailPassRoundtrip(t *testing.T) {
        store.SetEmailPass("app-password-Ω-42")
        if err := store.Save(); err != nil {
                t.Fatalf("Save: %v", err)
        }
        if got := store.EmailPass(); got != "app-password-Ω-42" {
                t.Fatalf("EmailPass = %q", got)
        }
        // на диске пароль зашифрован, а не лежит открытым текстом
        data, err := os.ReadFile(store.path)
        if err != nil {
                t.Fatalf("ReadFile: %v", err)
        }
        if strings.Contains(string(data), "app-password-Ω-42") {
                t.Fatalf("пароль SMTP лежит на диске открытым текстом!")
        }
        if !strings.Contains(string(data), encPrefix) {
                t.Fatalf("на диске нет зашифрованных значений")
        }
        store.SetEmailPass("")
        if got := store.EmailPass(); got != "" {
                t.Fatalf("SetEmailPass(\"\") не очистил пароль: %q", got)
        }
}

func TestEmailPassCorruptedCiphertext(t *testing.T) {
        // симуляция: конфиг перенесён с другой машины / ключ пересоздан —
        // в state.json лежит шифротекст, который не расшифровывается
        store.State.Settings.EmailPass = encPrefix + "!!!not-a-valid-ciphertext!!!"
        if got := store.EmailPass(); got != "" {
                t.Fatalf("v1.18.0: сбой расшифровки должен давать пустую строку, получено %q", got)
        }
        // Save() не должен уничтожать сбойное значение: шифротекст остаётся
        // на диске — вдруг ключ вернут (перенос конфига обратно)
        if err := store.Save(); err != nil {
                t.Fatalf("Save: %v", err)
        }
        data, _ := os.ReadFile(store.path)
        if !strings.Contains(string(data), encPrefix+"!!!not-a-valid-ciphertext!!!") {
                t.Fatalf("Save затёр сбойный шифротекст — восстановление стало невозможным")
        }
        // полю диалога подставляется пустота, а не шифротекст
        if got := store.EmailPass(); got != "" {
                t.Fatalf("после Save EmailPass должен оставаться пустым, получено %q", got)
        }
        store.State.Settings.EmailPass = ""
}

func TestSaveLoadRoundtrip(t *testing.T) {
        store.SetPassword("ssh-pass-777")
        store.SetEmailPass("smtp-pass-888")
        if err := store.Save(); err != nil {
                t.Fatalf("Save: %v", err)
        }
        // новый экземпляр хранилища по тому же пути (как при перезапуске)
        ns := &StateStore{path: store.path}
        ns.load()
        if got := ns.Password(); got != "ssh-pass-777" {
                t.Fatalf("Password после перезагрузки = %q", got)
        }
        if got := ns.EmailPass(); got != "smtp-pass-888" {
                t.Fatalf("EmailPass после перезагрузки = %q", got)
        }
        store.SetPassword("")
        store.SetEmailPass("")
}

func TestSmtpPassReady(t *testing.T) {
        s := Settings{EmailSMTP: "smtp.example.ru:465", EmailTo: "a@b.ru", EmailUser: "a@b.ru"}
        // SMTP настроен, пароль пуст → явная диагностика
        store.SetEmailPass("")
        err := smtpPassReady(s)
        if err == nil {
                t.Fatalf("ожидалась ошибка «пароль SMTP пуст»")
        }
        if !strings.Contains(err.Error(), "пароль SMTP пуст") {
                t.Fatalf("неожиданный текст ошибки: %v", err)
        }
        // пароль задан → готово
        store.SetEmailPass("pw")
        if err := smtpPassReady(s); err != nil {
                t.Fatalf("с паролем не должно быть ошибки: %v", err)
        }
        // SMTP не настроен
        store.SetEmailPass("")
        s2 := Settings{EmailSMTP: "", EmailTo: ""}
        if err := smtpPassReady(s2); err == nil || !strings.Contains(err.Error(), "не настроен") {
                t.Fatalf("неожиданное поведение без SMTP: %v", err)
        }
}
