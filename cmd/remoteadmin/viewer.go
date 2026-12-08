package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/gotk3/gotk3/gdk"
	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"
)

// viewer.go — встроенный просмотрщик файлов SFTP (v1.16.0).
//
// Раньше F3 показывал только текст, а двоичные файлы предлагали скачать.
// Теперь (просьба: «можно ли в SFTP сделать просмотрщика pdf, jpg и подобное?»):
//  - изображения (png/jpg/gif/bmp/webp/svg) — окно с зумом;
//  - PDF — если в системе есть pdftoppm (poppler-utils, есть в РЕД ОС 8),
//    страницы рендерятся и показываются в том же просмотрщике; иначе файл
//    открывается внешним приложением (xdg-open);
//  - остальное двоичное — как раньше (предложение скачать).

// imageMagic определяет формат по сигнатуре. Возвращает имя формата или "".
func imageMagic(data []byte) string {
	switch {
	case len(data) >= 8 && data[0] == 0x89 && string(data[1:4]) == "PNG":
		return "PNG"
	case len(data) >= 3 && data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF:
		return "JPEG"
	case len(data) >= 6 && (string(data[:6]) == "GIF87a" || string(data[:6]) == "GIF89a"):
		return "GIF"
	case len(data) >= 2 && string(data[:2]) == "BM":
		return "BMP"
	case len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP":
		return "WEBP"
	case len(data) >= 5 && strings.Contains(strings.ToLower(string(data[:min(512, len(data))])), "<svg"):
		return "SVG"
	}
	return ""
}

func isPDFData(data []byte) bool {
	return len(data) >= 5 && string(data[:5]) == "%PDF-"
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

var imgExtRe = regexp.MustCompile(`(?i)\.(png|jpe?g|gif|bmp|webp|svg|ico)$`)

// openFileViewer решает, чем показать файл (данные уже в памяти).
// Возвращает "" если показано, иначе текст ошибки.
func openFileViewer(name string, data []byte) string {
	if len(data) > 50*1024*1024 {
		return fmt.Sprintf("файл больше 50 МБ — скачайте его (F5) и откройте локально")
	}
	if f := imageMagic(data); f != "" || imgExtRe.MatchString(name) {
		if err := imageViewerDialog(name, data); err == nil {
			return ""
		}
		// pixbuf не смог — покажем как обычно не получится
		return "не удалось открыть изображение (возможно, формат не поддерживается библиотекой)"
	}
	if isPDFData(data) || strings.HasSuffix(strings.ToLower(name), ".pdf") {
		if pages, err := pdfRenderPages(data); err == nil && len(pages) > 0 {
			pdfViewerDialog(name, pages)
			return ""
		}
		// нет pdftoppm или рендер не удался — внешнее приложение
		if err2 := openExternally(name, data); err2 != nil {
			return err2.Error()
		}
		return ""
	}
	return "not-viewable"
}

// openExternally сохраняет во временный файл и открывает xdg-open.
func openExternally(name string, data []byte) error {
	tmp := filepath.Join(os.TempDir(), fmt.Sprintf("ra-view-%d-%s", time.Now().UnixNano(), filepath.Base(name)))
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	xdg, err := exec.LookPath("xdg-open")
	if err != nil {
		return fmt.Errorf("в системе нет pdftoppm (poppler-utils) и xdg-open — установите poppler-utils или скачайте файл (F5)")
	}
	if err := exec.Command(xdg, tmp).Start(); err != nil {
		return err
	}
	logf("info", "📂 %s открыт внешним приложением", name)
	return nil
}

// pixbufFromBytes загружает изображение из памяти через временный файл.
func pixbufFromBytes(data []byte, ext string) (*gdk.Pixbuf, error) {
	tmp, err := os.CreateTemp("", "ra-img-*"+ext)
	if err != nil {
		return nil, err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return nil, err
	}
	tmp.Close()
	defer os.Remove(tmpPath)
	return gdk.PixbufNewFromFile(tmpPath)
}

// imageViewerDialog показывает изображение с зумом (+/−/1:1, мышь-скролл).
func imageViewerDialog(name string, data []byte) error {
	ext := ".png"
	if i := strings.LastIndex(name, "."); i >= 0 {
		ext = name[i:]
	}
	pb, err := pixbufFromBytes(data, ext)
	if err != nil {
		return err
	}
	win, err := gtk.WindowNew(gtk.WINDOW_TOPLEVEL)
	if err != nil {
		return err
	}
	win.SetTitle(AppName + " · Просмотр: " + name)
	win.SetDefaultSize(760, 560)

	root := boxNew(gtk.ORIENTATION_VERTICAL, 4)
	toolbar := boxNew(gtk.ORIENTATION_HORIZONTAL, 6)

	scale := 1.0
	img, err := gtk.ImageNew()
	if err != nil {
		return err
	}
	var info *gtk.Label
	apply := func() {
		w, h := pb.GetWidth(), pb.GetHeight()
		nw, nh := int(float64(w)*scale), int(float64(h)*scale)
		if nw < 1 || nh < 1 || nw > 16000 || nh > 16000 {
			return
		}
		if scaled, err2 := pb.ScaleSimple(nw, nh, gdk.INTERP_BILINEAR); err2 == nil {
			img.SetFromPixbuf(scaled)
		}
		info.SetText(fmt.Sprintf("%d×%d · %d%%", w, h, int(scale*100)))
	}
	mkZoom := func(label string, delta float64) *gtk.Button {
		b := buttonNew(label)
		b.Connect("clicked", func() {
			scale += delta
			if scale < 0.05 {
				scale = 0.05
			}
			if scale > 16 {
				scale = 16
			}
			apply()
		})
		return b
	}
	toolbar.PackStart(mkZoom("−", -0.25), false, false, 0)
	toolbar.PackStart(mkZoom("+", 0.25), false, false, 0)
	btn100 := buttonNew("1:1")
	btn100.Connect("clicked", func() { scale = 1.0; apply() })
	toolbar.PackStart(btn100, false, false, 0)
	info = labelNew("")
	addClass(info, "ramuted")
	toolbar.PackStart(info, true, true, 0)
	root.PackStart(toolbar, false, false, 2)

	sc := scrolled(nil, 0)
	sc.SetVExpand(true)
	sc.Add(img)
	root.PackStart(sc, true, true, 0)
	win.Add(root)
	apply()
	win.ShowAll()
	return nil
}

// pdfRenderPages рендерит PDF в страницы через pdftoppm (poppler-utils).
func pdfRenderPages(data []byte) ([]*gdk.Pixbuf, error) {
	pp, err := exec.LookPath("pdftoppm")
	if err != nil {
		return nil, fmt.Errorf("pdftoppm не найден")
	}
	dir, err := os.MkdirTemp("", "ra-pdf-*")
	if err != nil {
		return nil, err
	}
	pdfPath := filepath.Join(dir, "doc.pdf")
	if err := os.WriteFile(pdfPath, data, 0600); err != nil {
		return nil, err
	}
	cmd := exec.Command(pp, "-png", "-r", "100", pdfPath, filepath.Join(dir, "pg"))
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("pdftoppm: %v: %s", err, strings.TrimSpace(string(out)))
	}
	files, _ := filepath.Glob(filepath.Join(dir, "pg-*.png"))
	if len(files) == 0 {
		return nil, fmt.Errorf("pdftoppm не вернул страницы")
	}
	var pages []*gdk.Pixbuf
	for _, f := range files {
		pb, err2 := gdk.PixbufNewFromFile(f)
		if err2 == nil {
			pages = append(pages, pb)
		}
	}
	defer os.RemoveAll(dir)
	if len(pages) == 0 {
		return nil, fmt.Errorf("страницы PDF не загрузились")
	}
	return pages, nil
}

// pdfViewerDialog показывает страницы PDF вертикальной лентой со зумом.
func pdfViewerDialog(name string, pages []*gdk.Pixbuf) {
	win, err := gtk.WindowNew(gtk.WINDOW_TOPLEVEL)
	if err != nil {
		return
	}
	win.SetTitle(AppName + " · PDF: " + name)
	win.SetDefaultSize(820, 640)

	root := boxNew(gtk.ORIENTATION_VERTICAL, 4)
	toolbar := boxNew(gtk.ORIENTATION_HORIZONTAL, 6)
	scale := 1.0
	viewport, _ := gtk.ScrolledWindowNew(nil, nil)
	viewport.SetVExpand(true)
	list := boxNew(gtk.ORIENTATION_VERTICAL, 10)
	viewport.Add(list)
	// держим ссылки на добавленные виджеты — GtkBox не отдаёт детей списком
	var items []gtk.IWidget

	apply := func() {
		for _, it := range items {
			list.Remove(it)
		}
		items = items[:0]
		for i, pb := range pages {
			w, h := pb.GetWidth(), pb.GetHeight()
			nw, nh := int(float64(w)*scale), int(float64(h)*scale)
			if nw < 1 || nh < 1 || nw > 16000 || nh > 16000 {
				continue
			}
			lb, _ := gtk.LabelNew(fmt.Sprintf("страница %d из %d", i+1, len(pages)))
			addClass(lb, "ramuted")
			list.PackStart(lb, false, false, 0)
			items = append(items, lb)
			img, _ := gtk.ImageNew()
			if scaled, err2 := pb.ScaleSimple(nw, nh, gdk.INTERP_BILINEAR); err2 == nil {
				img.SetFromPixbuf(scaled)
			}
			list.PackStart(img, false, false, 0)
			items = append(items, img)
		}
		list.ShowAll()
	}
	var info *gtk.Label
	mkZoom := func(label string, d float64) *gtk.Button {
		b := buttonNew(label)
		b.Connect("clicked", func() {
			scale += d
			if scale < 0.1 {
				scale = 0.1
			}
			if scale > 8 {
				scale = 8
			}
			apply()
		})
		return b
	}
	toolbar.PackStart(mkZoom("−", -0.2), false, false, 0)
	toolbar.PackStart(mkZoom("+", 0.2), false, false, 0)
	btn100 := buttonNew("1:1")
	btn100.Connect("clicked", func() { scale = 1.0; apply() })
	toolbar.PackStart(btn100, false, false, 0)
	info = labelNew(fmt.Sprintf("%d страниц", len(pages)))
	addClass(info, "ramuted")
	toolbar.PackStart(info, true, true, 0)
	root.PackStart(toolbar, false, false, 2)
	root.PackStart(viewport, true, true, 0)
	win.Add(root)
	apply()
	win.ShowAll()
	_ = glib.IdleAdd(func() bool { return false })
}
