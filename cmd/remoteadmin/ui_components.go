package main

// ui_components.go — фабрика UI-компонентов «Enterprise Desktop 2.0»
// (v1.25.0, Этап 1 ТЗ «Новый дизайн»): единые конструкторы карточек,
// бейджей и кнопок с иконками. Используется страницами «Обзор»,
// «Плагины», «Центр задач» и карточкой компьютера.

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/gotk3/gotk3/gdk"
	"github.com/gotk3/gotk3/gtk"
)

// NewCard — контейнер-карточка (CSS .racard: скругление 12px, рамка,
// фон панели). Внутри — вертикальный Box; заголовок добавляется
// конструктором NewCardTitle.
func NewCard() *gtk.Box {
	b, _ := gtk.BoxNew(gtk.ORIENTATION_VERTICAL, 8)
	addClass(b, "racard")
	return b
}

// NewCardTitle — заголовок карточки (CSS .ratitle), по левому краю.
func NewCardTitle(title string) *gtk.Label {
	t := labelNew(title)
	addClass(t, "ratitle")
	t.SetXAlign(0)
	return t
}

// NewBadge — цветной бейдж-статус (CSS .ra-badge + .ra-badge-<цвет>).
// colorClass: "", "green", "red", "yellow", "blue", "purple".
func NewBadge(text, colorClass string) *gtk.Label {
	l := labelNew(text)
	addClass(l, "ra-badge")
	if colorClass != "" {
		addClass(l, "ra-badge-"+colorClass)
	}
	return l
}

// NewPrimaryButton — главная кнопка действия (CSS suggested: акцентная
// заливка, белый текст) с опциональным значком iconKind (icons.go).
// Значок фиксируется белым цветом — акцентный фон есть во всех темах,
// поэтому автоматическая перекраска (registerIcon даёт цвет текста)
// здесь не нужна.
func NewPrimaryButton(label, iconKind string) *gtk.Button {
	b, _ := gtk.ButtonNew()
	addClass(b, "suggested")
	if iconKind != "" {
		row := boxNew(gtk.ORIENTATION_HORIZONTAL, 6)
		img, _ := gtk.ImageNew()
		setIcon(img, iconKind, currentPalette().OnAccent, 16)
		row.PackStart(img, false, false, 0)
		row.PackStart(labelNew(label), false, false, 0)
		b.Add(row)
	} else {
		b.SetLabel(label)
	}
	return b
}

// NewIconButton — плоская кнопка-значок (шапка, плитки, строки таблиц).
// Возвращается и кнопка, и её GtkImage — картинку можно перекрасить
// вручную (setIcon) при смене состояния.
func NewIconButton(iconKind, tooltip string) (*gtk.Button, *gtk.Image) {
	b, _ := gtk.ButtonNew()
	addClass(b, "flat")
	img, _ := gtk.ImageNew()
	setIcon(img, iconKind, currentPalette().Dim, 18)
	b.SetImage(img)
	b.SetTooltipText(tooltip)
	return b, img
}

// GetIconPixbuf — пиксельный буфер векторной иконки по имени (ТЗ
// «Новый дизайн», Этап 1: GetIconPixbuf(name string, size int)).
// Сначала пробует отрисовать SVG из assets/icons (загрузчик librsvg
// gdk-pixbuf, если установлен в системе); при его отсутствии — откат
// на программные line-иконки icons.go (тот же визуальный стиль:
// 24×24, штрих 1.8, перекраска в цвет подписи).
func GetIconPixbuf(name string, size int) *gdk.Pixbuf {
	if svg, ok := svgIcon(name); ok {
		tmp := filepath.Join(os.TempDir(), fmt.Sprintf("ra-icon-%s-%d.svg", name, os.Getpid()))
		if err := os.WriteFile(tmp, []byte(svg), 0644); err == nil {
			if pb, err := gdk.PixbufNewFromFileAtScale(tmp, size, size, true); err == nil && pb != nil {
				return pb
			}
		}
	}
	p := currentPalette()
	if pb := iconPixbuf(name, p.Dim, size); pb != nil {
		return pb
	}
	return nil
}
