package main

import (
	"bufio"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"

	"golang.org/x/crypto/scrypt"
	"golang.org/x/sys/unix"
)

// ---------- шифрование всего хранилища мастер-паролем ----------
//
// По умолчанию state.json шифрует только пароли ключом машины
// (secret.key). Мастер-пароль — опциональный режим: ВЕСЬ файл
// шифруется AES-256-GCM, ключ выводится из пароля через scrypt,
// соль хранится в заголовке файла. Без пароля файл бесполезен,
// и с другой машины его тоже не открыть без знания пароля.
//
// Формат: RAENC1:<base64_salt>:<base64_ciphertext>

const masterEncPrefix = "RAENC1:"

var (
	masterStateMu  sync.RWMutex
	masterPass     string // активный мастер-пароль (пуст = шифрование выключено)
	stateEncrypted bool   // файл на диске зашифрован
	pendingUnlock  bool   // файл зашифрован, пароль ещё не введён
	encryptedRaw   []byte // сырой зашифрованный контент до разблокировки
)

// masterStateSet — потокобезопасная запись состояния мастер-шифрования
// (v1.20.0: раньше глобалы менялись без замка из горутин).
func masterStateSet(encrypted, pending bool, raw []byte) {
	masterStateMu.Lock()
	defer masterStateMu.Unlock()
	stateEncrypted = encrypted
	pendingUnlock = pending
	encryptedRaw = raw
}

// masterActive — текущий мастер-пароль (для Save) под замком.
func masterActive() string {
	masterStateMu.RLock()
	defer masterStateMu.RUnlock()
	return masterPass
}

func masterKey(password, salt []byte) ([]byte, error) {
	return scrypt.Key(password, salt, 1<<15, 8, 1, 32)
}

// masterSeal шифрует данные мастер-паролем (с новой солью).
func masterSeal(data []byte, password string) ([]byte, error) {
	if password == "" {
		return nil, errors.New("пустой мастер-пароль")
	}
	salt := make([]byte, 16)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return nil, err
	}
	key, err := masterKey([]byte(password), salt)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	ct := gcm.Seal(nonce, nonce, data, salt) // соль — как AAD
	out := masterEncPrefix + base64.StdEncoding.EncodeToString(salt) +
		":" + base64.StdEncoding.EncodeToString(ct)
	return []byte(out), nil
}

// masterUnseal расшифровывает контент state.json.
func masterUnseal(raw []byte, password string) ([]byte, error) {
	s := strings.TrimPrefix(string(raw), masterEncPrefix)
	if s == string(raw) {
		return nil, errors.New("файл не зашифрован мастер-паролем")
	}
	parts := strings.SplitN(s, ":", 2)
	if len(parts) != 2 {
		return nil, errors.New("повреждённый формат хранилища")
	}
	salt, err1 := base64.StdEncoding.DecodeString(parts[0])
	ct, err2 := base64.StdEncoding.DecodeString(parts[1])
	if err1 != nil || err2 != nil {
		return nil, errors.New("повреждённый формат хранилища")
	}
	key, err := masterKey([]byte(password), salt)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(ct) < gcm.NonceSize() {
		return nil, errors.New("повреждённый формат хранилища")
	}
	nonce, body := ct[:gcm.NonceSize()], ct[gcm.NonceSize():]
	pt, err := gcm.Open(nil, nonce, body, salt)
	if err != nil {
		return nil, errors.New("неверный мастер-пароль")
	}
	return pt, nil
}

// stateFileIsEncrypted проверяет заголовок файла.
func stateFileIsEncrypted(raw []byte) bool {
	return strings.HasPrefix(string(raw), masterEncPrefix)
}

// enableMasterEncryption включаает шифрование всего state.json.
// Пароль запрашивается дважды (проверка), после чего файл переписывается.
func enableMasterEncryption(password string) error {
	// v1.20.0: минимум 8 символов — 4 подбираются мгновенно
	if len(password) < 8 {
		return errors.New("мастер-пароль короче 8 символов — так небезопасно")
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	st := store.State
	data, err := jsonMarshalIndent(&st)
	if err != nil {
		return err
	}
	sealed, err := masterSeal(data, password)
	if err != nil {
		return err
	}
	tmp := store.path + ".tmp"
	if err := os.WriteFile(tmp, sealed, 0600); err != nil {
		return err
	}
	if err := os.Rename(tmp, store.path); err != nil {
		return err
	}
	masterStateMu.Lock()
	masterPass = password
	stateEncrypted = true
	pendingUnlock = false
	encryptedRaw = nil
	masterStateMu.Unlock()
	return nil
}

// disableMasterEncryption выключает шифрование (нужен текущий пароль).
func disableMasterEncryption(password string) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	raw, err := os.ReadFile(store.path)
	if err != nil {
		return err
	}
	if !stateFileIsEncrypted(raw) {
		// уже расшифрован — просто сбросить состояние
		masterStateMu.Lock()
		masterPass = ""
		stateEncrypted = false
		masterStateMu.Unlock()
		return nil
	}
	data, err := masterUnseal(raw, password)
	if err != nil {
		return err
	}
	tmp := store.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	if err := os.Rename(tmp, store.path); err != nil {
		return err
	}
	masterStateMu.Lock()
	masterPass = ""
	stateEncrypted = false
	pendingUnlock = false
	masterStateMu.Unlock()
	return nil
}

// tryUnlockStore расшифровывает хранилище введённым паролем.
// При успехе пароль запоминается до конца сессии (для Save).
func tryUnlockStore(password string) error {
	masterStateMu.RLock()
	raw := encryptedRaw
	masterStateMu.RUnlock()
	if len(raw) == 0 {
		return errors.New("нет зашифрованных данных")
	}
	data, err := masterUnseal(raw, password)
	if err != nil {
		return err
	}
	store.mu.Lock()
	store.applyLoadedJSON(data)
	store.mu.Unlock()
	masterStateMu.Lock()
	masterPass = password
	stateEncrypted = true
	pendingUnlock = false
	encryptedRaw = nil
	masterStateMu.Unlock()
	return nil
}

// jsonMarshalIndent вынесен для тестов (без отражения в state.go).
func jsonMarshalIndent(v interface{}) ([]byte, error) {
	return jsonMarshal(v)
}

// masterStatusText — строка для настроек.
func masterStatusText() string {
	masterStateMu.RLock()
	defer masterStateMu.RUnlock()
	switch {
	case stateEncrypted && masterPass != "":
		return "Включено: state.json шифруется мастер-паролем (AES-256-GCM + scrypt)"
	case stateEncrypted && masterPass == "":
		return "Файл зашифрован — дождитесь разблокировки"
	default:
		return "Выключено: шифруются только пароли (ключ привязан к машине)"
	}
}

// pendingUnlockActive — нужно ли окно разблокировки (потокобезопасно).
func pendingUnlockActive() bool {
	masterStateMu.RLock()
	defer masterStateMu.RUnlock()
	return pendingUnlock
}

// readPasswordNoEcho читает строку пароля из терминала БЕЗ эха (демон).
// Раньше bufio.ReadString показывала пароль на экране каждому, кто
// заглянул в терминал/лог сеанса. Если stdin — не терминал (redirect,
// systemd), чтение идёт как раньше (с эхом), но предупреждаем.
func readPasswordNoEcho(prompt string) string {
	fmt.Print(prompt)
	fd := int(os.Stdin.Fd())
	old, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil {
		// не терминал — читаем с эхом
		rd := bufio.NewReader(os.Stdin)
		line, _ := rd.ReadString('\n')
		return strings.TrimSpace(line)
	}
	quiet := *old
	quiet.Lflag &^= unix.ECHO
	quiet.Lflag |= unix.ICANON | unix.ISIG
	if err := unix.IoctlSetTermios(fd, unix.TCSETS, &quiet); err == nil {
		defer func() {
			_ = unix.IoctlSetTermios(fd, unix.TCSETS, old)
		}()
	}
	rd := bufio.NewReader(os.Stdin)
	line, _ := rd.ReadString('\n')
	fmt.Println()
	return strings.TrimSpace(line)
}
