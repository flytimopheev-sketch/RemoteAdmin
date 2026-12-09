package main

// scheduler_cron_test.go — юнит-тесты cron-парсера (v1.18.0, пункт 5).
// Чистая логика: parseCron / cronParseField / cronNext / cronHuman.

import (
	"strings"
	"testing"
	"time"
)

func TestParseCronValid(t *testing.T) {
	cases := []string{
		"*/5 * * * *",
		"30 3 * * *",
		"0 9-18 * * 1-5",
		"15,45 */6 1,15 * *",
		"0 0 * * пн",
		"*/10 * * * сб,вс",
		"59 23 31 12 *",
		"1-5/2 * * * *",
	}
	for _, expr := range cases {
		if _, err := parseCron(expr); err != nil {
			t.Errorf("parseCron(%q): неожиданная ошибка: %v", expr, err)
		}
	}
}

func TestParseCronInvalid(t *testing.T) {
	cases := []string{
		"",            // пусто
		"* * * *",     // 4 поля
		"* * * * * *", // 6 полей
		"61 * * * *",  // минуты вне диапазона
		"* 25 * * *",  // часы вне диапазона
		"* * 32 * *",  // день вне диапазона
		"* * * 13 *",  // месяц вне диапазона
		"1,,3 * * * *", // пустой элемент списка
		"*/0 * * * *", // шаг 0
		"5-2 * * * *", // начало > конца
		"abc * * * *", // не число
	}
	for _, expr := range cases {
		if _, err := parseCron(expr); err == nil {
			t.Errorf("parseCron(%q): ожидалась ошибка, получено nil", expr)
		}
	}
}

func TestParseCronFieldSets(t *testing.T) {
	f, err := parseCron("*/15 * * * *")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	want := []int{0, 15, 30, 45}
	if len(f[0]) != len(want) {
		t.Fatalf("минуты: получено %v, ожидалось %v", f[0], want)
	}
	for i, v := range want {
		if f[0][i] != v {
			t.Fatalf("минуты: получено %v, ожидалось %v", f[0], want)
		}
	}
	// «3» для часов = ровно 03:00 (не диапазон 3..23)
	f, err = parseCron("* 3 * * *")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(f[1]) != 1 || f[1][0] != 3 {
		t.Fatalf("часы «3»: получено %v, ожидалось [3]", f[1])
	}
	// имена дней недели: пн=1 ... вс=0 (как в cron)
	f, err = parseCron("* * * * пн")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(f[4]) != 1 || f[4][0] != 1 {
		t.Fatalf("день «пн»: получено %v, ожидалось [1]", f[4])
	}
	// воскресенье по имени и по числу совпадают
	f1, _ := parseCron("* * * * вс")
	f2, _ := parseCron("* * * * 0")
	if len(f1[4]) != 1 || f2[4][0] != f1[4][0] {
		t.Fatalf("вс/0 не совпали: %v vs %v", f1[4], f2[4])
	}
}

func TestCronNextStepFive(t *testing.T) {
	// 12:02 → ближайший запуск каждые 5 минут = 12:05
	from := time.Date(2026, 12, 9, 12, 2, 30, 0, time.Local)
	next, err := cronNext("*/5 * * * *", from)
	if err != nil {
		t.Fatalf("cronNext: %v", err)
	}
	want := time.Date(2026, 12, 9, 12, 5, 0, 0, time.Local)
	if !next.Equal(want) {
		t.Fatalf("получено %s, ожидалось %s", next, want)
	}
	// строго после from: 12:05 → 12:10
	next2, _ := cronNext("*/5 * * * *", want)
	if !next2.Equal(time.Date(2026, 12, 9, 12, 10, 0, 0, time.Local)) {
		t.Fatalf("строгость: получено %s", next2)
	}
}

func TestCronNextDailyAt(t *testing.T) {
	// 00:10 → 03:30 того же дня
	from := time.Date(2026, 12, 9, 0, 10, 0, 0, time.Local)
	next, err := cronNext("30 3 * * *", from)
	if err != nil {
		t.Fatalf("cronNext: %v", err)
	}
	if !next.Equal(time.Date(2026, 12, 9, 3, 30, 0, 0, time.Local)) {
		t.Fatalf("получено %s", next)
	}
	// 04:00 → 03:30 следующего дня
	from = time.Date(2026, 12, 9, 4, 0, 0, 0, time.Local)
	next, _ = cronNext("30 3 * * *", from)
	if !next.Equal(time.Date(2026, 12, 10, 3, 30, 0, 0, time.Local)) {
		t.Fatalf("перенос на завтра: получено %s", next)
	}
}

func TestCronNextWeekday(t *testing.T) {
	// 9 декабря 2026 — вторник. «пн» (понедельник) → 14 декабря.
	from := time.Date(2026, 12, 9, 20, 0, 0, 0, time.Local)
	next, err := cronNext("0 9 * * пн", from)
	if err != nil {
		t.Fatalf("cronNext: %v", err)
	}
	if next.Weekday() != time.Monday {
		t.Fatalf("получен день недели %v, ожидался понедельник", next.Weekday())
	}
	if next.Day() != 14 {
		t.Fatalf("получено %d декабря, ожидалось 14", next.Day())
	}
}

func TestCronNextInvalid(t *testing.T) {
	if _, err := cronNext("bad expr here", time.Now()); err == nil {
		t.Fatalf("ожидалась ошибка для мусорного выражения")
	}
}

func TestCronHuman(t *testing.T) {
	s := cronHuman("*/5 * * * *")
	if s == "" {
		t.Fatalf("cronHuman вернул пустую строку")
	}
	if !strings.Contains(s, "5") {
		t.Fatalf("cronHuman не упомянул шаг: %q", s)
	}
	// расшифровка не должна падать на имени дня недели
	if s := cronHuman("0 9 * * пн"); s == "" {
		t.Fatalf("cronHuman(пн) пуст")
	}
}
