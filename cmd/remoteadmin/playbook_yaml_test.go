package main

// playbook_yaml_test.go — тесты обмена плейбуками с ansible (v1.15.0):
// экспорт → импорт должен восстанавливать задачи без потерь,
// а стандартные модули ansible — распознаваться без маркеров «# ra:».

import (
	"strings"
	"testing"
)

func TestPlaybookYAMLRoundTrip(t *testing.T) {
	orig := []PlaybookTask{
		{Type: "command", Source: "df -h; echo 'quote: test'", Name: "Диски"},
		{Type: "copy", Source: "/tmp/a.conf", Dest: "/etc/a.conf", Root: true},
		{Type: "service", Source: "nginx", Action: "restart"},
		{Type: "package", Source: "htop,git", Action: "install"},
		{Type: "replace", Dest: "/etc/sysctl.conf", Search: "ip_forward=0", Replace: "ip_forward=1"},
		{Type: "script", Source: "/opt/scripts/fix.sh"},
		{Type: "command", Source: "line1\nline2", RunIf: "on_failure", AllowRetry: true, RetryCount: 2, RetryDelaySec: 5},
	}
	y := exportPlaybookYAML("Тест", orig, map[string]string{"port": "8080"})
	tasks, vars, warns := importPlaybookYAML(y)
	if len(warns) > 0 {
		t.Logf("warns: %v", warns)
	}
	if len(tasks) != len(orig) {
		t.Fatalf("задач %d, ожидалось %d (%v)", len(tasks), len(orig), warns)
	}
	if vars["port"] != "8080" {
		t.Errorf("vars не восстановлены: %v", vars)
	}
	for i := range orig {
		a, b := orig[i], tasks[i]
		if a.Type != b.Type {
			t.Errorf("%d: type %s ≠ %s", i, a.Type, b.Type)
		}
		if strings.TrimSpace(a.Source) != strings.TrimSpace(b.Source) {
			t.Errorf("%d: source %q ≠ %q", i, a.Source, b.Source)
		}
		if a.Dest != b.Dest {
			t.Errorf("%d: dest %q ≠ %q", i, a.Dest, b.Dest)
		}
		if a.Root != b.Root {
			t.Errorf("%d: root %v ≠ %v", i, a.Root, b.Root)
		}
		if a.Action != b.Action {
			t.Errorf("%d: action %q ≠ %q", i, a.Action, b.Action)
		}
		if a.Search != b.Search || a.Replace != b.Replace {
			t.Errorf("%d: replace %q/%q ≠ %q/%q", i, a.Search, a.Replace, b.Search, b.Replace)
		}
		if a.RunIf != b.RunIf {
			t.Errorf("%d: run_if %q ≠ %q", i, a.RunIf, b.RunIf)
		}
		if a.RetryCount != b.RetryCount {
			t.Errorf("%d: retry %d ≠ %d", i, a.RetryCount, b.RetryCount)
		}
	}
}

func TestImportPlainAnsible(t *testing.T) {
	y := `---
- name: Простой плейбук
  hosts: all
  tasks:
    - name: Версия ОС
      ansible.builtin.command: cat /etc/os-release
    - name: Перезапуск SSH
      systemd:
        name: sshd
        state: restarted
      become: true
    - name: Установка пакетов
      dnf:
        name:
          - htop
        state: present
`
	tasks, _, warns := importPlaybookYAML(y)
	if len(warns) > 0 {
		t.Logf("warns: %v", warns)
	}
	if len(tasks) != 3 {
		t.Fatalf("задач %d, ожидалось 3 (%v)", len(tasks), warns)
	}
	if tasks[0].Type != "command" || !strings.Contains(tasks[0].Source, "/etc/os-release") {
		t.Errorf("command: %+v", tasks[0])
	}
	if tasks[1].Type != "service" || tasks[1].Source != "sshd" || tasks[1].Action != "restart" || !tasks[1].Root {
		t.Errorf("systemd: %+v", tasks[1])
	}
	if tasks[2].Type != "package" || !strings.Contains(tasks[2].Source, "htop") || tasks[2].Action != "install" {
		t.Errorf("dnf: %+v", tasks[2])
	}
}
