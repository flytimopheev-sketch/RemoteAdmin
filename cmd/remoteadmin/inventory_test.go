package main

// inventory_test.go — тесты сборщика и экспорта инвентаризации
// (Этап 6 ТЗ «Новый дизайн»): парсер вывода, CSV-паспорт, минимальный
// XLSX (zip открывается, части на месте).

import (
	"archive/zip"
	"bytes"
	"strings"
	"testing"
	"time"
)

func sampleInvOutput() string {
	return strings.Join([]string{
		"INV|os|РЕД ОС 8.2",
		"INV|kernel|6.6.0-redos",
		"INV|vendor|Yandex",
		"INV|product|VM-Server",
		"INV|cpu|Intel(R) Xeon(R) Gold 6248R @ 3.00GHz",
		"INV|cores|8",
		"INV|ram|16384",
		"INV|swap|2048",
		"DF|/dev/mapper/root 50G 21G 29G 42% /",
		"DF|/dev/sdb1 916G 140G 776G 16% /data",
		"PKG|bash|5.1.8-9.el8",
		"PKG|openssh-server|8.0p1-25.el8_10",
		"PKG|nginx|1.24.0-1.el8",
		"",
		"лишняя строка без префикса — игнорируется",
	}, "\n")
}

func TestParseInvSnapshot(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	s := parseInvSnapshot("10.0.0.5", sampleInvOutput(), now)
	if s.Host != "10.0.0.5" || s.Time != "2026-12-22 12:00:00" {
		t.Fatalf("хост/время: %+v", s)
	}
	if s.OS != "РЕД ОС 8.2" || s.Kernel != "6.6.0-redos" {
		t.Fatalf("ОС/ядро: %q %q", s.OS, s.Kernel)
	}
	if s.Vendor != "Yandex" || s.Product != "VM-Server" {
		t.Fatalf("DMI: %q %q", s.Vendor, s.Product)
	}
	if s.CPUModel != "Intel(R) Xeon(R) Gold 6248R @ 3.00GHz" || s.Cores != 8 {
		t.Fatalf("CPU: %q %d", s.CPUModel, s.Cores)
	}
	if s.RAMMB != 16384 || s.SwapMB != 2048 {
		t.Fatalf("RAM/swap: %d %d", s.RAMMB, s.SwapMB)
	}
	if len(s.Disks) != 2 {
		t.Fatalf("дисков %d, хочу 2", len(s.Disks))
	}
	d := s.Disks[0]
	if d.FS != "/dev/mapper/root" || d.Size != "50G" || d.Used != "21G" ||
		d.Avail != "29G" || d.Use != "42%" || d.Mount != "/" {
		t.Fatalf("диск: %+v", d)
	}
	if len(s.Packages) != 3 || s.Packages[1].Name != "openssh-server" ||
		s.Packages[1].Ver != "8.0p1-25.el8_10" {
		t.Fatalf("пакеты: %+v", s.Packages)
	}
}

func TestParseInvSnapshotEmpty(t *testing.T) {
	s := parseInvSnapshot("h", "", time.Now())
	if s.Host != "h" || s.OS != "" || len(s.Disks) != 0 || len(s.Packages) != 0 {
		t.Fatalf("пустой вывод должен дать пустой снимок: %+v", s)
	}
}

func TestInvExportCSV(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	s := parseInvSnapshot("10.0.0.5", sampleInvOutput(), now)
	csv := string(invExportCSV(s))
	if !strings.HasPrefix(csv, "\uFEFF") {
		t.Fatal("CSV должен начинаться с BOM")
	}
	if !strings.Contains(csv, "Операционная система;РЕД ОС 8.2") {
		t.Fatalf("нет строки ОС: %s", csv[:200])
	}
	if !strings.Contains(csv, "/dev/mapper/root;50G;21G;29G;42%;/") {
		t.Fatal("нет строки диска")
	}
	if !strings.Contains(csv, "bash;5.1.8-9.el8") {
		t.Fatal("нет пакета в паспорте")
	}
	// экранирование значения с точкой с запятой
	s2 := &InvSnapshot{Host: "a;b", OS: "x"}
	if !strings.Contains(string(invExportCSV(s2)), "\"a;b\"") {
		t.Fatal("поле с «;» не экранировано")
	}
}

func TestInvExportXLSX(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	s := parseInvSnapshot("10.0.0.5", sampleInvOutput(), now)
	data, err := invExportXLSX(s)
	if err != nil {
		t.Fatalf("invExportXLSX: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("zip не открывается: %v", err)
	}
	want := map[string]bool{
		"[Content_Types].xml": false, "_rels/.rels": false,
		"xl/workbook.xml": false, "xl/_rels/workbook.xml.rels": false,
		"xl/worksheets/sheet1.xml": false, "xl/worksheets/sheet2.xml": false,
	}
	for _, f := range zr.File {
		if _, ok := want[f.Name]; ok {
			want[f.Name] = true
		}
	}
	for n, seen := range want {
		if !seen {
			t.Fatalf("в xlsx нет части %s", n)
		}
	}
	// содержимое листа оборудования
	for _, f := range zr.File {
		if f.Name == "xl/worksheets/sheet1.xml" {
			rc, _ := f.Open()
			var buf bytes.Buffer
			_, _ = buf.ReadFrom(rc)
			rc.Close()
			sx := buf.String()
			if !strings.Contains(sx, "РЕД ОС 8.2") {
				t.Fatal("в sheet1 нет значения ОС")
			}
			if !strings.Contains(sx, "/dev/mapper/root") {
				t.Fatal("в sheet1 нет диска")
			}
		}
	}
}

func TestFormatPackageList(t *testing.T) {
	out := formatPackageList([]InvPkg{{Name: "bash", Ver: "5.1"}, {Name: "vim"}})
	want := "bash — 5.1\nvim"
	if out != want {
		t.Fatalf("formatPackageList: %q, хочу %q", out, want)
	}
}
