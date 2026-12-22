package main

// cairo_widgets.go — векторные виджеты на Cairo для «Enterprise Desktop 2.0»
// (v1.25.0, Этап 3 ТЗ «Новый дизайн»). Используются страницей «Обзор»
// (dashboard.go): кольцевые индикаторы нагрузки (drawRingGauge),
// сглаженные графики (drawSparkline) и кольцевая диаграмма распределения
// компьютеров по группам (drawDonut).
//
// Все функции принимают цвета строками (#rrggbb или rgba(...), как в CSS
// палитры из theme.go) и переводят их в Cairo через hexToRGBA (ui.go),
// поэтому темы применяются без дублирования цветовых констант.
// Текст рисуется штатными средствами Cairo (SetFontSize/ShowText — API
// есть в vendor/github.com/gotk3/gotk3/cairo/text.go).

import (
	"math"

	"github.com/gotk3/gotk3/cairo"
)

// DonutPart — один сектор кольцевой диаграммы drawDonut.
type DonutPart struct {
	Label string  // название сектора (для легенды GtkLabel; в Cairo не рисуется)
	Value float64 // числовое значение сектора
	Color string  // цвет сектора (#rrggbb / rgba(...))
}

// cairoSource — установить источник краски по строке цвета палитры.
func cairoSource(ctx *cairo.Context, col string) {
	r, g, b, a := hexToRGBA(col)
	ctx.SetSourceRGBA(r, g, b, a)
}

// cairoSourceAlpha — то же с множителем прозрачности (для приглушённых
// подложек и «следов» колец). Итоговая прозрачность ограничена 0..1.
func cairoSourceAlpha(ctx *cairo.Context, col string, alphaMul float64) {
	r, g, b, a := hexToRGBA(col)
	a *= alphaMul
	if a > 1 {
		a = 1
	}
	if a < 0 {
		a = 0
	}
	ctx.SetSourceRGBA(r, g, b, a)
}

// cairoShowCentered — рисует текст s с центром в точке (cx, cy).
// Размер шрифта задаёт вызывающая сторона через ctx.SetFontSize.
func cairoShowCentered(ctx *cairo.Context, s string, cx, cy float64) {
	ext := ctx.TextExtents(s)
	ctx.MoveTo(cx-ext.Width/2-ext.XBearing, cy-ext.Height/2-ext.YBearing)
	ctx.ShowText(s)
}

// drawRingGauge — кольцевой индикатор-«пончик»: фоновое кольцо (цвет
// рамки текущей палитры, усиленный множителем прозрачности) и активная
// дуга цветом color от угла -π/2 (12 часов) по часовой на 2π*pct.
// Толщина кольца ~8 px, в центре — подпись caption (обычно «NN%»)
// размером ~radius/3. pct — доля 0..1.
func drawRingGauge(ctx *cairo.Context, cx, cy, radius float64, pct float64, color string, caption string) {
	p := currentPalette()
	const lw = 8.0 // толщина кольца, px
	if radius < lw+4 {
		radius = lw + 4
	}
	// начало отсчёта — «12 часов»; в GTK/Cairo y растёт вниз,
	// поэтому -π/2 даёт верхнюю точку окружности
	st := -pi / 2

	// фоновое кольцо (след): cairo_arc добавляет линию от текущей точки
	// пути к началу дуги, поэтому перед каждой дугой делаем MoveTo точно
	// в её стартовую точку — соединительная линия вырождается в точку
	ctx.SetLineWidth(lw)
	ctx.SetLineCap(cairo.LINE_CAP_ROUND)
	cairoSourceAlpha(ctx, p.Border, 3)
	ctx.MoveTo(cx+radius*math.Cos(st), cy+radius*math.Sin(st))
	ctx.Arc(cx, cy, radius, st, st+2*pi)
	ctx.Stroke()

	// активная дуга
	if pct > 0 {
		ctx.SetLineWidth(lw)
		ctx.SetLineCap(cairo.LINE_CAP_ROUND)
		cairoSource(ctx, color)
		end := st + 2*pi*clamp01(pct)
		ctx.MoveTo(cx+radius*math.Cos(st), cy+radius*math.Sin(st))
		ctx.Arc(cx, cy, radius, st, end)
		ctx.Stroke()
	}

	// подпись-процент в центре кольца
	if caption == "" {
		return
	}
	fs := radius / 3
	if fs < 9 {
		fs = 9
	}
	cairoSource(ctx, p.Text)
	ctx.SetFontSize(fs)
	cairoShowCentered(ctx, caption, cx, cy)
}

// drawSparkline — сглаженный график по точкам со значениями 0..100
// (значения выше 100 расширяют шкалу: нормировка на max(100, max(pts))).
// Точки распределяются равномерно по ширине w, линия 2 px со скруглёнными
// соединениями (LINE_JOIN_ROUND). Сглаживание — кубическими кривыми
// Безье (Catmull-Rom → Bezier), поэтому не требуется cairo.SetLineJoin
// для «углов»: их попросту нет.
func drawSparkline(ctx *cairo.Context, x, y, w, h float64, pts []float64, color string) {
	if len(pts) < 2 || w < 4 || h < 4 {
		return
	}
	maxV := 100.0
	for _, v := range pts {
		if v > maxV {
			maxV = v
		}
	}
	n := len(pts)
	px := make([]float64, n)
	py := make([]float64, n)
	for i, v := range pts {
		px[i] = x + w*float64(i)/float64(n-1)
		py[i] = y + h*(1-clamp01(v/maxV))
	}
	ctx.SetLineWidth(2)
	ctx.SetLineJoin(cairo.LINE_JOIN_ROUND)
	ctx.SetLineCap(cairo.LINE_CAP_ROUND)
	cairoSource(ctx, color)
	ctx.MoveTo(px[0], py[0])
	for i := 0; i < n-1; i++ {
		// соседи для касательных (на краях — дублируются)
		i0 := i - 1
		if i0 < 0 {
			i0 = 0
		}
		i3 := i + 2
		if i3 > n-1 {
			i3 = n - 1
		}
		// Catmull-Rom → кубическая кривая Безье: контрольные точки
		// смещаются на 1/6 расстояния до соседних точек
		c1x := px[i] + (px[i+1]-px[i0])/6
		c1y := py[i] + (py[i+1]-py[i0])/6
		c2x := px[i+1] - (px[i3]-px[i])/6
		c2y := py[i+1] - (py[i3]-py[i])/6
		ctx.CurveTo(c1x, c1y, c2x, c2y, px[i+1], py[i+1])
	}
	ctx.Stroke()
}

// drawDonut — кольцевая диаграмма из секторов parts. Начало — угол -π/2
// (12 часов), сектора идут по часовой стрелке, между ними зазор ~0.02 рад.
// Толщина кольца = rOuter*(1-holeRatio) (holeRatio — доля «дырки» 0..0.95).
// Легенда рисуется отдельно GtkLabel-ами (см. dashboard.go), текст в
// Cairo не выводится.
func drawDonut(ctx *cairo.Context, cx, cy, rOuter float64, holeRatio float64, parts []DonutPart) {
	p := currentPalette()
	if holeRatio < 0 {
		holeRatio = 0
	}
	if holeRatio > 0.95 {
		holeRatio = 0.95
	}
	if rOuter < 8 {
		return
	}
	lw := rOuter * (1 - holeRatio)
	if lw < 4 {
		lw = 4
	}
	rMid := rOuter - lw/2

	// суммарное значение — база пропорций секторов
	var total float64
	for _, part := range parts {
		if part.Value > 0 {
			total += part.Value
		}
	}

	const gap = 0.02 // зазор между секторами, радиан
	ctx.SetLineWidth(lw)
	ctx.SetLineCap(cairo.LINE_CAP_BUTT)

	if total <= 0 {
		// пусто: рисуем бледное кольцо-заглушку
		cairoSourceAlpha(ctx, p.Border, 3)
		st := -pi / 2
		ctx.MoveTo(cx+rMid*math.Cos(st), cy+rMid*math.Sin(st))
		ctx.Arc(cx, cy, rMid, st, st+2*pi)
		ctx.Stroke()
		return
	}

	angle := -pi / 2
	for _, part := range parts {
		if part.Value <= 0 {
			continue
		}
		span := 2 * pi * part.Value / total
		st := angle + gap/2
		en := angle + span - gap/2
		if en > st {
			cairoSource(ctx, part.Color)
			ctx.MoveTo(cx+rMid*math.Cos(st), cy+rMid*math.Sin(st))
			ctx.Arc(cx, cy, rMid, st, en)
			ctx.Stroke()
		}
		angle += span
	}
}
