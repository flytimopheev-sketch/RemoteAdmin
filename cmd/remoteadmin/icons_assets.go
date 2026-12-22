package main

// icons_assets.go — встроенная библиотека векторных иконок (ТЗ «Новый
// дизайн», Этап 1: каталог assets/icons/ + go:embed). Единый формат:
// viewBox 0 0 24 24, stroke-width 1.75, stroke="currentColor" — цвет
// задаёт потребитель (GTK-загрузчик: системная палитра; веб-дашборд:
// CSS-переменные темы).

import "embed"

//go:embed assets/icons
var iconsFS embed.FS

// svgIcon возвращает текст SVG-иконки по имени (без расширения).
// Используется GetIconPixbuf (GTK) и может подключаться к HTML-шаблонам
// локального дашборда (restapi.go).
func svgIcon(name string) (string, bool) {
	b, err := iconsFS.ReadFile("assets/icons/" + name + ".svg")
	if err != nil {
		return "", false
	}
	return string(b), true
}
