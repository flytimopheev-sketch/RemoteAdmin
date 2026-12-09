package main

// crypto_test.go — юнит-тесты менеджера секретов (v1.18.0, пункт 5):
// AES-256-GCM шифрование значений и мастер-шифрование хранилища.
// Ключ создаётся в XDG_CONFIG_HOME временного каталога (см. main_test.go).

import (
	"bytes"
	"strings"
	"testing"
)

func TestEncryptDecryptRoundtrip(t *testing.T) {
	vals := []string{"пароль приложения", "P@ssw0rd-42", "ключ-с-юникодом-🔐", "a"}
	for _, v := range vals {
		enc, err := encryptString(v)
		if err != nil {
			t.Fatalf("encryptString(%q): %v", v, err)
		}
		if !strings.HasPrefix(enc, encPrefix) {
			t.Fatalf("encryptString(%q): нет префикса %q: %q", v, encPrefix, enc)
		}
		got, err := decryptString(enc)
		if err != nil {
			t.Fatalf("decryptString: %v", err)
		}
		if got != v {
			t.Fatalf("roundtrip: получено %q, ожидалось %q", got, v)
		}
	}
}

func TestEncryptEmptyAndLegacy(t *testing.T) {
	// пустое значение не шифруется
	if enc, err := encryptString(""); err != nil || enc != "" {
		t.Fatalf("encryptString(\"\") = %q, %v", enc, err)
	}
	// legacy-plaintext (из старых state.json) расшифровывается «как есть»
	got, err := decryptString("старый пароль без шифрования")
	if err != nil || got != "старый пароль без шифрования" {
		t.Fatalf("legacy plaintext: %q, %v", got, err)
	}
}

func TestEncryptNonceUnique(t *testing.T) {
	a, _ := encryptString("одинаковый текст")
	b, _ := encryptString("одинаковый текст")
	if a == b {
		t.Fatalf("nonce повторяется: шифротексты совпали")
	}
}

func TestDecryptCorrupted(t *testing.T) {
	enc, _ := encryptString("секрет")
	// повреждаем тело шифротекста
	bad := encPrefix + strings.Repeat("A", len(enc)-len(encPrefix))
	if _, err := decryptString(bad); err == nil {
		t.Fatalf("повреждённое значение должно давать ошибку")
	}
	// обрезанный base64
	if _, err := decryptString(encPrefix + "###"); err == nil {
		t.Fatalf("некорректный base64 должен давать ошибку")
	}
	// подмена последнего байта → GCM auth не пройдёт
	enc2, _ := encryptString("секрет")
	raw := []byte(strings.TrimPrefix(enc2, encPrefix))
	raw[len(raw)-1] ^= 0xFF
	if _, err := decryptString(encPrefix + string(raw)); err == nil {
		t.Fatalf("подменённый шифротекст должен давать ошибку")
	}
}

func TestDecMustFallback(t *testing.T) {
	// v1.18.0: сбой расшифровки → пустая строка (не шифротекст!)
	if got := decMust("enc:v1:bad!!!");
		got != "" {
		t.Fatalf("decMust(повреждённое) = %q, ожидалось \"\"", got)
	}
	// legacy-plaintext проходит
	if got := decMust("простой текст"); got != "простой текст" {
		t.Fatalf("decMust(plaintext) = %q", got)
	}
	// пустое — пустое
	if got := decMust(""); got != "" {
		t.Fatalf("decMust(\"\") = %q", got)
	}
}

func TestMasterSealRoundtrip(t *testing.T) {
	data := []byte(`{"hosts":[{"ip":"10.0.0.1"}],"note":"текст с кириллицей"}`)
	sealed, err := masterSeal(data, "СильныйПароль-1")
	if err != nil {
		t.Fatalf("masterSeal: %v", err)
	}
	if bytes.Equal(sealed, data) {
		t.Fatalf("sealed == plaintext")
	}
	if !stateFileIsEncrypted(sealed) {
		t.Fatalf("stateFileIsEncrypted не распознал запечатанный файл")
	}
	opened, err := masterUnseal(sealed, "СильныйПароль-1")
	if err != nil {
		t.Fatalf("masterUnseal: %v", err)
	}
	if !bytes.Equal(opened, data) {
		t.Fatalf("roundtrip: получено %q", opened)
	}
	// неверный пароль
	if _, err := masterUnseal(sealed, "ДругойПароль"); err == nil {
		t.Fatalf("неверный мастер-пароль должен давать ошибку")
	}
}

func TestStateFileIsEncrypted(t *testing.T) {
	if stateFileIsEncrypted([]byte(`{"hosts":[]}`)) {
		t.Fatalf("обычный JSON не должен считаться запечатанным")
	}
	if stateFileIsEncrypted([]byte("")) {
		t.Fatalf("пустой файл не должен считаться запечатанным")
	}
}
