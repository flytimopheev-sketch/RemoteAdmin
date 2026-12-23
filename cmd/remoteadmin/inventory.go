package main

// inventory.go — сборщик инвентаризации (Этап 6 ТЗ «Новый дизайн»):
// фоновый сбор через SSH базовых параметров железа (CPU, RAM, диски,
// DMI) и списка установленного ПО, сохранение снимков в SQLite
// (internal/storage), показ в «Карточке компьютера» и экспорт паспорта
// в CSV/XLSX (export_inventory.go). GUI не блокируется: сбор идёт через
// общий раннер runParallel, как у быстрых действий.

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/gotk3/gotk3/glib"
)

// InvPkg — позиция установленного ПО.
type InvPkg struct {
	Name string `json:"name"`
	Ver  string `json:"ver"`
}

// InvDisk — смонтированная файловая система (из df -hP).
type InvDisk struct {
	FS    string `json:"fs"`
	Size  string `json:"size"`
	Used  string `json:"used"`
	Avail string `json:"avail"`
	Use   string `json:"use"`
	Mount string `json:"mount"`
}

// InvSnapshot — снимок состояния хоста (один сбор = железо + ПО).
type InvSnapshot struct {
	Host     string    `json:"host"`
	Time     string    `json:"time"`
	OS       string    `json:"os,omitempty"`
	Kernel   string    `json:"kernel,omitempty"`
	Vendor   string    `json:"vendor,omitempty"`
	Product  string    `json:"product,omitempty"`
	CPUModel string    `json:"cpu_model,omitempty"`
	Cores    int       `json:"cores,omitempty"`
	RAMMB    int       `json:"ram_mb,omitempty"`
	SwapMB   int       `json:"swap_mb,omitempty"`
	Disks    []InvDisk `json:"disks,omitempty"`
	Packages []InvPkg  `json:"packages,omitempty"`
}

// invCollectScript — одна SSH-команда, собирающая всё сразу. Каждая
// секция терпима к отсутствию утилит (РЕД ОС: rpm; Debian/Ubuntu: dpkg).
const invCollectScript = `
. /etc/os-release 2>/dev/null && echo "INV|os|$PRETTY_NAME"
echo "INV|kernel|$(uname -r 2>/dev/null)"
[ -r /sys/class/dmi/id/sys_vendor ] && echo "INV|vendor|$(cat /sys/class/dmi/id/sys_vendor 2>/dev/null)"
[ -r /sys/class/dmi/id/product_name ] && echo "INV|product|$(cat /sys/class/dmi/id/product_name 2>/dev/null)"
if command -v lscpu >/dev/null 2>&1; then
  echo "INV|cpu|$(lscpu 2>/dev/null | sed -n 's/^Model name:[[:space:]]*//p' | head -1)"
  echo "INV|cores|$(lscpu 2>/dev/null | sed -n 's/^CPU(s):[[:space:]]*//p' | head -1)"
else
  echo "INV|cpu|$(sed -n 's/^model name[[:space:]]*: //p' /proc/cpuinfo 2>/dev/null | head -1)"
  echo "INV|cores|$(grep -c '^processor' /proc/cpuinfo 2>/dev/null)"
fi
echo "INV|ram|$(free -m 2>/dev/null | awk '$1=="Mem:"{print $2}' | head -1)"
echo "INV|swap|$(free -m 2>/dev/null | awk '$1=="Swap:"{print $2}' | head -1)"
df -hP 2>/dev/null | awk 'NR>1 && $1 ~ /^\// {print "DF|"$0}'
if command -v rpm >/dev/null 2>&1; then
  rpm -qa --qf 'PKG|%{NAME}|%{VERSION}-%{RELEASE}\n' 2>/dev/null | head -5000
elif command -v dpkg-query >/dev/null 2>&1; then
  dpkg-query -W -f='PKG|${Package}|${Version}\n' 2>/dev/null | head -5000
fi
true
`

// runInventoryCollect запускает сбор снимков на перечисленных хостах.
// Результаты сохраняются в SQLite; карточка компьютера обновляется,
// если открыта на этом хосте.
func runInventoryCollect(ips []string) {
	if len(ips) == 0 {
		warnDialog(app.window, "Не выбрано ни одного хоста")
		return
	}
	if !needCreds() {
		return
	}
	logf("info", "🗂 Инвентаризация: %d хост(ов)…", len(ips))
	app.setStatus("Сбор инвентаризации…")
	go runParallel(ips, "Инвентаризация", func(ip string) (string, error) {
		out, err := execOnHost(ip, invCollectScript, false)
		if err != nil {
			return "", err
		}
		now := time.Now()
		snap := parseInvSnapshot(ip, out, now)
		if err := saveInvSnapshotKinds(snap, now); err != nil {
			logf("warn", "Инвентаризация %s: снимок не сохранён (%v)", ip, err)
		}
		// карточка компьютера открыта на этом хосте — перерисовать
		if app.cardUI != nil && app.cardUI.cur == ip {
			glib.IdleAdd(func() { app.cardUI.refresh() })
		}
		return fmt.Sprintf("ОС: %s; CPU: %s; RAM: %d МБ; ПО: %d поз.; дисков: %d",
			emptyDash(snap.OS), emptyDash(snap.CPUModel), snap.RAMMB,
			len(snap.Packages), len(snap.Disks)), nil
	})
}

// saveInvSnapshotKinds режет снимок на два вида (железо / ПО) и сохраняет.
func saveInvSnapshotKinds(snap *InvSnapshot, now time.Time) error {
	if snap == nil {
		return fmt.Errorf("нет снимка")
	}
	if appDB == nil {
		return errNoStorage
	}
	hw := *snap
	hw.Packages = nil
	hwJSON, err := json.Marshal(&hw)
	if err == nil {
		if err := saveInvSnapshot(snap.Host, invKindHardware, now, hwJSON); err != nil {
			return err
		}
	}
	sw := InvSnapshot{Host: snap.Host, Time: snap.Time, Packages: snap.Packages}
	swJSON, err := json.Marshal(&sw)
	if err != nil {
		return err
	}
	return saveInvSnapshot(snap.Host, invKindSoftware, now, swJSON)
}

// parseInvSnapshot разбирает вывод invCollectScript (INV|, DF|, PKG|).
func parseInvSnapshot(ip, out string, now time.Time) *InvSnapshot {
	s := &InvSnapshot{Host: ip, Time: now.Format("2006-01-02 15:04:05")}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		switch {
		case strings.HasPrefix(line, "INV|"):
			parts := strings.SplitN(line, "|", 3)
			if len(parts) != 3 {
				continue
			}
			k, v := parts[1], strings.TrimSpace(parts[2])
			switch k {
			case "os":
				s.OS = v
			case "kernel":
				s.Kernel = v
			case "vendor":
				s.Vendor = v
			case "product":
				s.Product = v
			case "cpu":
				s.CPUModel = v
			case "cores":
				s.Cores, _ = strconv.Atoi(strings.TrimSpace(strings.Split(v, ",")[0]))
			case "ram":
				s.RAMMB, _ = strconv.Atoi(v)
			case "swap":
				s.SwapMB, _ = strconv.Atoi(v)
			}
		case strings.HasPrefix(line, "DF|"):
			parts := strings.Fields(strings.TrimPrefix(line, "DF|"))
			if len(parts) < 6 {
				continue
			}
			s.Disks = append(s.Disks, InvDisk{
				FS: parts[0], Size: parts[1], Used: parts[2],
				Avail: parts[3], Use: parts[4], Mount: parts[5],
			})
		case strings.HasPrefix(line, "PKG|"):
			parts := strings.SplitN(strings.TrimPrefix(line, "PKG|"), "|", 2)
			if len(parts) != 2 || parts[0] == "" {
				continue
			}
			s.Packages = append(s.Packages, InvPkg{
				Name: parts[0], Ver: strings.TrimSpace(parts[1]),
			})
		}
	}
	return s
}

// loadInvHardware / loadInvSoftware — снимки для карточки компьютера.
func loadInvHardware(ip string) (*InvSnapshot, time.Time, bool) {
	return loadInvParsed(ip, invKindHardware)
}

func loadInvSoftware(ip string) (*InvSnapshot, time.Time, bool) {
	return loadInvParsed(ip, invKindSoftware)
}

func loadInvParsed(ip, kind string) (*InvSnapshot, time.Time, bool) {
	data, ts, ok := loadInvSnapshot(ip, kind)
	if !ok {
		return nil, time.Time{}, false
	}
	var s InvSnapshot
	if json.Unmarshal(data, &s) != nil {
		return nil, time.Time{}, false
	}
	return &s, ts, true
}

// emptyDash — прочерк для пустых значений в сводке.
func emptyDash(v string) string {
	if strings.TrimSpace(v) == "" {
		return "—"
	}
	return v
}

// formatPackageList — многострочный список «имя — версия» для TextView
// вкладки «Программы».
func formatPackageList(pkgs []InvPkg) string {
	var b strings.Builder
	for i, p := range pkgs {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString(p.Name)
		if p.Ver != "" {
			b.WriteString(" — ")
			b.WriteString(p.Ver)
		}
	}
	return b.String()
}
