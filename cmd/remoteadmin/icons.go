package main

// icons.go — programmatic UI icons for RemoteAdmin.
//
// Icons are drawn in a 24×24 design space, rasterized at 4× supersampling
// (binary coverage + box downsample gives free anti-aliasing) and cached as
// PNG files in a per-user temp dir. No external assets needed.
//
// Style (v1.14.0): боковые глифы перерисованы в СОВРЕМЕННОМ линейном
// стиле (тонкий штрих 1.7–1.9 px с круглыми окончаниями — как Lucide/
// Feather/Fluent): жалоба v1.13.0 — «иконки вкладки мультяшно похожи,
// не современно». Сплошные силуэты заменены контурными значками —
// на цветной плитке они читаются не хуже, но выглядят по-взрослому.

import (
        "fmt"
        "image"
        "image/png"
        "math"
        "os"
        "path/filepath"

        "github.com/gotk3/gotk3/gdk"
        "github.com/gotk3/gotk3/gtk"
)

const iconDesign = 24 // design space size
const iconSS = 4      // supersampling factor

type icoBuf struct {
        px int
        a  []float64
}

func newIco() *icoBuf {
        n := iconDesign * iconSS
        return &icoBuf{px: n, a: make([]float64, n*n)}
}

func ic01(v float64) float64 {
        if v < 0 {
                return 0
        }
        if v > 1 {
                return 1
        }
        return v
}

// cov sets alpha of a stroke/fill given distance-to-shape in design units.
func (b *icoBuf) cov(x0, y0, x1, y1, halfW float64) {
        b.paint(x0, y0, x1, y1, halfW, 1)
}

// covCut carves a stroke OUT of the existing shape (sets alpha 0).
func (b *icoBuf) covCut(x0, y0, x1, y1, halfW float64) {
        b.paint(x0, y0, x1, y1, halfW, 0)
}

func (b *icoBuf) paint(x0, y0, x1, y1, halfW float64, val float64) {
        x0 *= iconSS
        y0 *= iconSS
        x1 *= iconSS
        y1 *= iconSS
        hw := halfW * iconSS
        px0 := int(math.Max(0, math.Min(x0, x1)-hw-2))
        px1 := int(math.Min(float64(b.px), math.Max(x0, x1)+hw+2))
        py0 := int(math.Max(0, math.Min(y0, y1)-hw-2))
        py1 := int(math.Min(float64(b.px), math.Max(y0, y1)+hw+2))
        for py := py0; py < py1; py++ {
                for px := px0; px < px1; px++ {
                        fx, fy := float64(px)+0.5, float64(py)+0.5
                        // distance to segment
                        dx, dy := x1-x0, y1-y0
                        l2 := dx*dx + dy*dy
                        var d float64
                        if l2 == 0 {
                                d = math.Hypot(fx-x0, fy-y0)
                        } else {
                                t := ic01((fx-x0)*dx + (fy-y0)*dy)
                                t /= l2
                                d = math.Hypot(fx-(x0+t*dx), fy-(y0+t*dy))
                        }
                        if d <= hw {
                                b.a[py*b.px+px] = val
                        }
                }
        }
}

func rrectDist(fx, fy, x, y, w, h, r float64) float64 {
        cx, cy := x+w/2, y+h/2
        hx, hy := w/2-r, h/2-r
        qx := math.Abs(fx-cx) - hx
        qy := math.Abs(fy-cy) - hy
        ox, oy := math.Max(qx, 0), math.Max(qy, 0)
        return math.Hypot(ox, oy) + math.Min(math.Max(qx, qy), 0) - r
}

func (b *icoBuf) rrect(x, y, w, h, r, sw float64, val float64, mode int) {
        // mode 0: fill inside; 1: stroke ring; 2: cut inside; 3: cut ring
        hw := sw / 2 * iconSS
        px0 := int(math.Max(0, (x-hw)*iconSS-2))
        px1 := int(math.Min(float64(b.px), (x+w+hw)*iconSS+2))
        py0 := int(math.Max(0, (y-hw)*iconSS-2))
        py1 := int(math.Min(float64(b.px), (y+h+hw)*iconSS+2))
        for py := py0; py < py1; py++ {
                for px := px0; px < px1; px++ {
                        fx, fy := (float64(px)+0.5)/iconSS, (float64(py)+0.5)/iconSS
                        d := rrectDist(fx, fy, x, y, w, h, r)
                        var inside bool
                        switch mode {
                        case 0, 2:
                                inside = d <= 0
                        default:
                                inside = math.Abs(d)*iconSS <= hw
                        }
                        if inside {
                                if mode <= 1 {
                                        b.a[py*b.px+px] = 1
                                } else {
                                        b.a[py*b.px+px] = 0
                                }
                        }
                }
        }
}

func (b *icoBuf) rrectFill(x, y, w, h, r float64)          { b.rrect(x, y, w, h, r, 0, 1, 0) }
func (b *icoBuf) rrectCut(x, y, w, h, r float64)           { b.rrect(x, y, w, h, r, 0, 0, 2) }
func (b *icoBuf) rrectStroke(x, y, w, h, r, sw float64)    { b.rrect(x, y, w, h, r, sw, 1, 1) }
func (b *icoBuf) rrectCutStroke(x, y, w, h, r, sw float64) { b.rrect(x, y, w, h, r, sw, 0, 3) }

func (b *icoBuf) circle(cx, cy, r float64, val float64) {
        px0 := int(math.Max(0, (cx-r)*iconSS-1))
        px1 := int(math.Min(float64(b.px), (cx+r)*iconSS+1))
        py0 := int(math.Max(0, (cy-r)*iconSS-1))
        py1 := int(math.Min(float64(b.px), (cy+r)*iconSS+1))
        for py := py0; py < py1; py++ {
                for px := px0; px < px1; px++ {
                        fx, fy := (float64(px)+0.5)/iconSS, (float64(py)+0.5)/iconSS
                        if math.Hypot(fx-cx, fy-cy) <= r {
                                b.a[py*b.px+px] = val
                        }
                }
        }
}

func (b *icoBuf) circleFill(cx, cy, r float64) { b.circle(cx, cy, r, 1) }
func (b *icoBuf) circleCut(cx, cy, r float64)  { b.circle(cx, cy, r, 0) }

func (b *icoBuf) circleStroke(cx, cy, r, sw float64) {
        hw := sw / 2 * iconSS
        px0 := int(math.Max(0, (cx-r-sw)*iconSS-1))
        px1 := int(math.Min(float64(b.px), (cx+r+sw)*iconSS+1))
        py0 := int(math.Max(0, (cy-r-sw)*iconSS-1))
        py1 := int(math.Min(float64(b.px), (cy+r+sw)*iconSS+1))
        for py := py0; py < py1; py++ {
                for px := px0; px < px1; px++ {
                        fx, fy := (float64(px)+0.5)/iconSS, (float64(py)+0.5)/iconSS
                        d := math.Abs(math.Hypot(fx-cx, fy-cy)-r) * iconSS
                        if d <= hw {
                                b.a[py*b.px+px] = 1
                        }
                }
        }
}

// triFill fills a triangle (barycentric test).
func (b *icoBuf) triFill(ax, ay, bx, by, cx, cy float64) { b.tri(ax, ay, bx, by, cx, cy, 1) }

// triCut carves a triangle out of the shape.
func (b *icoBuf) triCut(ax, ay, bx, by, cx, cy float64) { b.tri(ax, ay, bx, by, cx, cy, 0) }

func (b *icoBuf) tri(ax, ay, bx, by, cx, cy, val float64) {
        px0 := int(math.Max(0, math.Min(ax, math.Min(bx, cx))*iconSS-1))
        px1 := int(math.Min(float64(b.px), math.Max(ax, math.Max(bx, cx))*iconSS+1))
        py0 := int(math.Max(0, math.Min(ay, math.Min(by, cy))*iconSS-1))
        py1 := int(math.Min(float64(b.px), math.Max(ay, math.Max(by, cy))*iconSS+1))
        sgn := func(x1, y1, x2, y2, x3, y3 float64) float64 {
                return (x1-x3)*(y2-y3) - (x2-x3)*(y1-y3)
        }
        for py := py0; py < py1; py++ {
                for px := px0; px < px1; px++ {
                        fx, fy := (float64(px)+0.5)/iconSS, (float64(py)+0.5)/iconSS
                        d1 := sgn(fx, fy, ax, ay, bx, by)
                        d2 := sgn(fx, fy, bx, by, cx, cy)
                        d3 := sgn(fx, fy, cx, cy, ax, ay)
                        neg := d1 < 0 || d2 < 0 || d3 < 0
                        pos := d1 > 0 || d2 > 0 || d3 > 0
                        if !(neg && pos) {
                                b.a[py*b.px+px] = val
                        }
                }
        }
}

// polyline strokes a chain of segments.
func (b *icoBuf) polyline(pts [][2]float64, sw float64) {
        for i := 0; i+1 < len(pts); i++ {
                b.cov(pts[i][0], pts[i][1], pts[i+1][0], pts[i+1][1], sw/2)
        }
}

// arc strokes a circular arc from a0 to a1 (radians, CCW) — smooth curves
// for moon/shield/folder glyphs (v1.14.0).
func (b *icoBuf) arc(cx, cy, r, a0, a1, sw float64) {
        steps := int(math.Abs(a1-a0)*r/0.35) + 2
        if steps < 8 {
                steps = 8
        }
        pts := make([][2]float64, 0, steps+1)
        for i := 0; i <= steps; i++ {
                a := a0 + (a1-a0)*float64(i)/float64(steps)
                pts = append(pts, [2]float64{cx + r*math.Cos(a), cy + r*math.Sin(a)})
        }
        b.polyline(pts, sw)
}

// polylineCut carves a chain of segments out of the shape.
func (b *icoBuf) polylineCut(pts [][2]float64, sw float64) {
        for i := 0; i+1 < len(pts); i++ {
                b.covCut(pts[i][0], pts[i][1], pts[i+1][0], pts[i+1][1], sw/2)
        }
}

// ---------- icon painters (24×24 design space) ----------
//
// v1.14.0 — СОВРЕМЕННЫЙ линейный стиль: тонкий контур 1.7–1.9 px,
// круглые окончания (cov даёт их бесплатно), минимум заливки.
// Направление: Lucide/Feather (VS Code, GNOME 45+, Fluent).

const icoSW = 1.8 // базовая толщина штриха

var iconPainters = map[string]func(b *icoBuf){
        // сервер: два блока-контура с точкой и линией-«лотком» внутри
        "server": func(b *icoBuf) {
                b.rrectStroke(3.0, 3.6, 18.0, 7.4, 2.2, icoSW)
                b.circleFill(6.3, 7.3, 1.15)
                b.cov(10.4, 7.3, 17.6, 7.3, 0.8)
                b.rrectStroke(3.0, 13.0, 18.0, 7.4, 2.2, icoSW)
                b.circleFill(6.3, 16.7, 1.15)
                b.cov(10.4, 16.7, 17.6, 16.7, 0.8)
        },
        // плейбук: круг-контур с треугольником «пуск» внутри
        "play": func(b *icoBuf) {
                b.circleStroke(12, 12, 8.9, icoSW)
                b.triFill(10.2, 7.9, 10.2, 16.1, 16.9, 12.0)
        },
        // шаблоны: две карточки-контура, передняя поверх задней со «щелью»
        "copy": func(b *icoBuf) {
                b.rrectStroke(3.2, 3.2, 12.4, 12.4, 2.6, icoSW)
                b.rrectCut(7.0, 7.0, 15.4, 15.4, 4.2) // «ореол» передней карточки — задняя видимо проходит под ней
                b.rrectStroke(8.6, 8.6, 12.2, 12.2, 2.6, icoSW)
        },
        // цепочка: два звена-контура, левое проходит перед правым
        "chain": func(b *icoBuf) {
                b.rrectStroke(8.8, 8.9, 12.6, 6.2, 3.1, icoSW)
                b.rrectCut(1.0, 7.3, 15.8, 9.4, 4.7) // «ореол» левого звена + щель
                b.rrectStroke(2.6, 8.9, 12.6, 6.2, 3.1, icoSW)
        },
        // планировщик: круг-контур со стрелками-часами
        "clock": func(b *icoBuf) {
                b.circleStroke(12, 12.2, 8.6, icoSW)
                b.polyline([][2]float64{{12, 7.7}, {12, 12.4}, {15.9, 14.9}}, icoSW)
        },
        // мониторинг: экран-контур с пульсовой линией
        "pulse": func(b *icoBuf) {
                b.rrectStroke(2.8, 4.2, 18.4, 15.6, 3.2, icoSW)
                b.polyline([][2]float64{{5.2, 12}, {8.2, 12}, {10.6, 7.8}, {13.4, 16.2}, {15.4, 12}, {18.8, 12}}, icoSW)
        },
        // плагины: пазл-плитка — контур квадрата с выступом сверху и снизу
        // (модуль-расширение, линейный стиль Lucide)
        "plugin": func(b *icoBuf) {
                b.rrectStroke(4.6, 6.4, 14.8, 11.2, 2.6, icoSW)
                // выступ-паз сверху и снизу — полукруглые «замки» пазла
                b.polyline([][2]float64{{9.2, 6.4}, {9.2, 5.0}, {12.0, 5.0}, {12.0, 6.4}}, icoSW)
                b.polyline([][2]float64{{12.0, 17.6}, {12.0, 19.0}, {14.8, 19.0}, {14.8, 17.6}}, icoSW)
                // точка-«стык» в центре
                b.circleFill(9.7, 12.0, 1.35)
        },
        // shield с галочкой: аудит/безопасность — контур щита с плавным низом
        "shield": func(b *icoBuf) {
                b.polyline([][2]float64{
                        {12, 2.9}, {19.6, 5.7}, {19.6, 11.8},
                        {19.3, 15.3}, {17.6, 18.2}, {14.6, 20.2}, {12, 21.0},
                        {9.4, 20.2}, {6.4, 18.2}, {4.7, 15.3}, {4.4, 11.8},
                        {4.4, 5.7}, {12, 2.9},
                }, icoSW)
                b.polyline([][2]float64{{8.9, 11.5}, {11.3, 13.9}, {15.3, 9.4}}, icoSW)
        },
        // SFTP: папка-контур с язычком
        "folder": func(b *icoBuf) {
                b.rrectStroke(2.9, 6.9, 18.2, 12.6, 2.4, icoSW)
                b.polyline([][2]float64{{2.9, 7.9}, {2.9, 4.6}, {9.0, 4.6}, {11.2, 6.9}}, icoSW)
        },
        // терминалы: окно-контур с промптом «>_»
        "term": func(b *icoBuf) {
                b.rrectStroke(2.8, 3.6, 18.4, 16.8, 3.0, icoSW)
                b.polyline([][2]float64{{6.4, 8.6}, {9.8, 12.0}, {6.4, 15.4}}, icoSW)
                b.cov(12.2, 15.4, 17.0, 15.4, 0.85)
        },
        // журнал: документ-контур со строками
        "doc": func(b *icoBuf) {
                b.rrectStroke(4.6, 2.8, 14.8, 18.4, 2.6, icoSW)
                b.cov(7.9, 7.8, 16.1, 7.8, 0.8)
                b.cov(7.9, 11.6, 16.1, 11.6, 0.8)
                b.cov(7.9, 15.4, 12.9, 15.4, 0.8)
        },
        // ползунки: настройки — линии с кружками
        "sliders": func(b *icoBuf) {
                b.polyline([][2]float64{{3.2, 7}, {20.8, 7}}, icoSW)
                b.polyline([][2]float64{{3.2, 12}, {20.8, 12}}, icoSW)
                b.polyline([][2]float64{{3.2, 17}, {20.8, 17}}, icoSW)
                b.circleFill(15.2, 7, 2.5)
                b.circleFill(8.4, 12, 2.5)
                b.circleFill(17.0, 17, 2.5)
        },
        // v1.15.0: настройки — классическая ШЕСТЕРЁНКА (линейная): жалоба —
        // «иконки настройки… мультяшные, нарисовать по серьёзному».
        // Кольцо + 8 зубьев + ось, как в Lucide settings / Fluent.
        "gear": func(b *icoBuf) {
                b.circleStroke(12, 12, 5.4, icoSW)
                b.circleStroke(12, 12, 1.9, icoSW)
                for i := 0; i < 8; i++ {
                        a := float64(i) * math.Pi / 4
                        b.cov(12+7.0*math.Cos(a), 12+7.0*math.Sin(a),
                                12+9.8*math.Cos(a), 12+9.8*math.Sin(a), 1.35)
                }
        },
        // moon: dark theme active — контурный полумесяц
        "moon": func(b *icoBuf) {
                b.circleStroke(11.6, 12.4, 7.9, icoSW)
                b.circleCut(17.6, 7.8, 6.9) // срезаем правый верх кольца — полумесяц
        },
        // sun: light theme active
        "sun": func(b *icoBuf) {
                b.circleStroke(12, 12, 4.4, icoSW)
                for i := 0; i < 8; i++ {
                        a := float64(i) * math.Pi / 4
                        b.cov(12+6.6*math.Cos(a), 12+6.6*math.Sin(a), 12+9.2*math.Cos(a), 12+9.2*math.Sin(a), 0.8)
                }
        },
        // молния: быстрые действия — контур без рамки
        "bolt": func(b *icoBuf) {
                b.polyline([][2]float64{{13.6, 3.2}, {7.6, 13.2}, {12.0, 13.2}, {10.4, 20.8}, {16.4, 10.4}, {12.0, 10.4}, {13.6, 3.2}}, icoSW)
        },
        // «i» в круге: о программе — контур
        "info": func(b *icoBuf) {
                b.circleStroke(12, 12, 8.9, icoSW)
                b.circleFill(12, 7.7, 1.15)
                b.cov(12, 10.8, 12, 16.4, 0.9)
        },
        // звезда: избранное — контур
        "star": func(b *icoBuf) {
                cx, cy, r1, r2 := 12.0, 12.4, 8.9, 3.9
                var pts [][2]float64
                for i := 0; i < 10; i++ {
                        r := r1
                        if i%2 == 1 {
                                r = r2
                        }
                        a := -math.Pi/2 + float64(i)*math.Pi/5
                        pts = append(pts, [2]float64{cx + r*math.Cos(a), cy + r*math.Sin(a)})
                }
                pts = append(pts, pts[0])
                b.polyline(pts, icoSW)
        },
        // стрелки сравнения: diff панелей SFTP
        "diff": func(b *icoBuf) {
                b.polyline([][2]float64{{4.6, 8.4}, {19.4, 8.4}}, icoSW)
                b.polyline([][2]float64{{16.2, 5.2}, {19.4, 8.4}, {16.2, 11.6}}, icoSW)
                b.polyline([][2]float64{{19.4, 15.6}, {4.6, 15.6}}, icoSW)
                b.polyline([][2]float64{{7.8, 12.4}, {4.6, 15.6}, {7.8, 18.8}}, icoSW)
        },

        // ---- v1.23.0: значки кнопок панели «Действия» (тот же линейный
        // стиль Lucide/Feather — жалоба: «в кнопках нет иконок, приходится
        // читать каждую подпись») ----

        // диск (дисковые разделы): корпус + индикатор + штрих-линия
        "disk": func(b *icoBuf) {
                b.rrectStroke(3.0, 7.4, 18.0, 9.2, 2.2, icoSW)
                b.circleFill(6.6, 12.0, 1.15)
                b.cov(12.0, 12.0, 15.6, 12.0, 0.8)
        },
        // обновления: стрелка вниз в открытую коробку (доступны новые пакеты)
        "updates": func(b *icoBuf) {
                b.rrectStroke(3.4, 12.8, 17.2, 7.6, 2.0, icoSW)
                b.cov(12, 3.0, 12, 10.2, 1.0)
                b.polyline([][2]float64{{8.8, 7.2}, {12, 10.6}, {15.2, 7.2}}, 1.0)
        },
        // пользователь: голова + плечи (Кто входил)
        "user": func(b *icoBuf) {
                b.circleStroke(12, 8.4, 3.7, icoSW)
                b.arc(12, 16.8, 5.8, 0.45, math.Pi-0.45, icoSW)
        },
        // перезагрузка: круговая стрелка (rotate-cw)
        "restart": func(b *icoBuf) {
                b.arc(12, 12, 6.8, 1.15, 6.0, icoSW)
                b.triFill(18.4, 10.6, 15.8, 7.2, 20.6, 6.0)
        },
        // выключение: классический ⏻ — вертикаль в круге с разрывом сверху
        "power": func(b *icoBuf) {
                b.arc(12, 12.6, 7.0, 0.75, 2*math.Pi-0.75, icoSW)
                b.cov(12, 3.2, 12, 11.4, 1.0)
        },
        // принтер: верхний лист, корпус с индикатором, выходной лист
        "printer": func(b *icoBuf) {
                b.rrectStroke(6.8, 2.8, 10.4, 4.2, 1.2, icoSW)
                b.rrectStroke(3.2, 7.4, 17.6, 6.0, 1.8, icoSW)
                b.circleFill(16.9, 10.4, 1.05)
                b.rrectStroke(7.2, 13.8, 9.6, 7.2, 1.2, icoSW)
        },
        // глаз: миндалевидный контур из двух дуг + зрачок (показать пароль)
        "eye": func(b *icoBuf) {
                b.arc(12, 12, 8.0, 0.55, math.Pi-0.55, icoSW)
                b.arc(12, 12, 8.0, math.Pi+0.55, 2*math.Pi-0.55, icoSW)
                b.circleFill(12, 12, 2.5)
        },
        // v1.24.0: глобус — контур сферы с экватором и меридианом (веб-панели).
        // Меридиан — эллипс rx=3.8/ry=8.6, приближается ломаной из 28 точек.
        "globe": func(b *icoBuf) {
                b.circleStroke(12, 12, 8.6, icoSW)
                // экватор — хорда по краям круга
                b.cov(3.6, 12.0, 20.4, 12.0, icoSW/2)
                // меридиан-эллипс
                pts := make([][2]float64, 0, 29)
                for i := 0; i <= 28; i++ {
                        a := -math.Pi + (2*math.Pi)*float64(i)/28
                        pts = append(pts, [2]float64{12 + 3.8*math.Cos(a), 12 + 8.6*math.Sin(a)})
                }
                b.polyline(pts, icoSW)
        },
        // v1.24.0: карандаш — диагональный корпус + наконечник (правка плиток).
        "pencil": func(b *icoBuf) {
                // корпус: толстый диагональный штрих 45°
                b.polyline([][2]float64{{14.2, 5.6}, {18.4, 9.8}}, 2.6)
                // торец-ластик сверху (перпендикулярный штрих)
                b.polyline([][2]float64{{12.9, 6.9}, {17.1, 11.1}}, icoSW)
                // наконечник: треугольник вниз-влево, кончик (8.6, 15.6)
                b.triFill(8.6, 15.6, 11.55, 12.65, 13.75, 14.85)
        },

        // ---- v1.25.0 «Enterprise Desktop 2.0»: новые значки ----

        // dashboard «Обзор»: сетка 2×2 плиток, правая нижняя — залитая
        // (как в макете remoteadmin3.html)
        "dash": func(b *icoBuf) {
                b.rrectStroke(3.2, 3.2, 7.4, 7.4, 1.9, icoSW)
                b.rrectStroke(13.4, 3.2, 7.4, 7.4, 1.9, icoSW)
                b.rrectStroke(3.2, 13.4, 7.4, 7.4, 1.9, icoSW)
                b.rrectFill(13.4, 13.4, 7.4, 7.4, 2.1)
        },
        // «гамбургер» — свернуть/развернуть сайдбар
        "menu": func(b *icoBuf) {
                b.polyline([][2]float64{{4.0, 7.0}, {20.0, 7.0}}, icoSW)
                b.polyline([][2]float64{{4.0, 12.0}, {20.0, 12.0}}, icoSW)
                b.polyline([][2]float64{{4.0, 17.0}, {20.0, 17.0}}, icoSW)
        },
        // колокольчик уведомлений: верхний купол + юбка + язычок
        "bell": func(b *icoBuf) {
                b.arc(12, 12.2, 6.3, math.Pi+0.22, 2*math.Pi-0.22, icoSW)
                b.polyline([][2]float64{{5.9, 11.8}, {5.6, 14.6}, {18.4, 14.6}, {18.1, 11.8}}, icoSW)
                b.circleFill(12, 17.3, 1.5)
        },
        // лупа глобального поиска (Ctrl+K)
        "search": func(b *icoBuf) {
                b.circleStroke(10.6, 10.6, 5.6, icoSW)
                b.polyline([][2]float64{{14.9, 14.9}, {19.3, 19.3}}, icoSW)
        },
}

// iconRGBA renders an icon kind in the given hex color at given pixel size.
func iconRGBA(kind, hexcolor string, size int) (*image.RGBA, bool) {
        return iconRGBA2(kind, hexcolor, hexcolor, 1.0, size)
}

// iconRGBA2 renders an icon kind with a vertical two-color gradient
// (hexA сверху → hexB снизу) и общим множителем прозрачности alpha.
func iconRGBA2(kind, hexA, hexB string, alpha float64, size int) (*image.RGBA, bool) {
        p, ok := iconPainters[kind]
        if !ok {
                return nil, false
        }
        b := newIco()
        p(b)
        img := image.NewRGBA(image.Rect(0, 0, size, size))
        ar, ag, ab, _ := hexToRGBA(hexA)
        br, bg, bb, _ := hexToRGBA(hexB)
        if os.Getenv("RA_ICON_DEBUG") != "" {
                fmt.Printf("[icondbg] kind=%s hexA=%q -> (%.3f,%.3f,%.3f) hexB=%q -> (%.3f,%.3f,%.3f) alpha=%.2f size=%d\n",
                        kind, hexA, ar, ag, ab, hexB, br, bg, bb, alpha, size)
        }
        if alpha <= 0 {
                alpha = 1
        }
        ss := iconDesign * iconSS
        for y := 0; y < size; y++ {
                t := 0.0
                if size > 1 {
                        t = float64(y) / float64(size-1)
                }
                r := ar + (br-ar)*t
                g := ag + (bg-ag)*t
                bl := ab + (bb-ab)*t
                for x := 0; x < size; x++ {
                        var sum float64
                        // map each destination pixel to its ss×ss footprint
                        sx0 := x * ss / size
                        sx1 := (x + 1) * ss / size
                        sy0 := y * ss / size
                        sy1 := (y + 1) * ss / size
                        cnt := 0
                        for sy := sy0; sy < sy1; sy++ {
                                for sx := sx0; sx < sx1; sx++ {
                                        sum += b.a[sy*ss+sx]
                                        cnt++
                                }
                        }
                        if cnt == 0 {
                                continue
                        }
                        av := sum / float64(cnt)
                        if av <= 0.02 {
                                continue
                        }
                        i := img.PixOffset(x, y)
                        // NB: image.RGBA хранит ПРЕМУЛЬТИПЛИЦИРОВАННЫЙ цвет. Раньше мы
                        // писали straight-alpha — png-энкодер при обратном преобразовании
                        // переполнял uint8 и «мутировал» цвета (жалоба «иконки мутные»).
                        pm := ic01(av * alpha)
                        img.Pix[i] = uint8(ic01(r*pm) * 255)
                        img.Pix[i+1] = uint8(ic01(g*pm) * 255)
                        img.Pix[i+2] = uint8(ic01(bl*pm) * 255)
                        img.Pix[i+3] = uint8(pm * 255)
                }
        }
        return img, true
}

// iconCacheDir returns (and creates) the temp dir for rendered icons.
func iconCacheDir() string {
        d := filepath.Join(os.TempDir(), fmt.Sprintf("remoteadmin-icons-%d", os.Getuid()))
        _ = os.MkdirAll(d, 0700)
        return d
}

var iconPixbufs = map[string]*gdk.Pixbuf{}

// iconPixbufGrad returns a pixbuf for kind/colors/alpha/size, rendered lazily.
func iconPixbufGrad(kind, hexA, hexB string, alpha float64, size int) *gdk.Pixbuf {
        key := fmt.Sprintf("%s_%s_%s_%.2f_%d", kind, hexA, hexB, alpha, size)
        if p, ok := iconPixbufs[key]; ok && p != nil {
                return p
        }
        img, ok := iconRGBA2(kind, hexA, hexB, alpha, size)
        if !ok {
                return nil
        }
        fn := filepath.Join(iconCacheDir(), key+".png")
        f, err := os.Create(fn)
        if err != nil {
                return nil
        }
        err = png.Encode(f, img)
        f.Close()
        if err != nil {
                return nil
        }
        pb, err := gdk.PixbufNewFromFile(fn)
        if err != nil {
                return nil
        }
        iconPixbufs[key] = pb
        return pb
}

// iconPixbuf returns a pixbuf for kind/color/size, rendering+loading lazily.
func iconPixbuf(kind, hexcolor string, size int) *gdk.Pixbuf {
        return iconPixbufGrad(kind, hexcolor, hexcolor, 1.0, size)
}

// setIcon installs a rendered icon into a GtkImage.
func setIcon(img *gtk.Image, kind, hexcolor string, size int) {
        pb := iconPixbufGrad(kind, hexcolor, hexcolor, 1.0, size)
        if pb != nil {
                img.SetFromPixbuf(pb)
        }
}

// ---- v1.23.0: реестр значков кнопок (панель «Действия», глаза паролей) —
// перекрашиваются при смене темы. Жалоба: иконки кнопок не реагировали на
// тему и могли остаться плохо видимыми. ----

type uiIconRef struct {
        img  *gtk.Image
        kind string
}

var uiIcons []uiIconRef

// registerIcon запоминает GtkImage для перекраски в refreshUIIcons().
func registerIcon(img *gtk.Image, kind string) {
        uiIcons = append(uiIcons, uiIconRef{img: img, kind: kind})
}

// refreshUIIcons перекрашивает зарегистрированные значки под текущую тему
// (цвет текста — читаем на любом фоне; вызывается из applyTheme).
func refreshUIIcons() {
        p, _ := paletteOf(store.State.Settings.Theme)
        col := p.Text
        glibIdle(func() {
                for _, r := range uiIcons {
                        setIcon(r.img, r.kind, col, 14)
                }
        })
}

// setIconGrad installs a gradient-rendered icon (современный duotone).
func setIconGrad(img *gtk.Image, kind, hexA, hexB string, alpha float64, size int) {
        pb := iconPixbufGrad(kind, hexA, hexB, alpha, size)
        if pb != nil {
                img.SetFromPixbuf(pb)
        }
}

var _ = fmt.Sprintf
