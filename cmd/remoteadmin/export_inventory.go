package main

// export_inventory.go — экспорт паспорта оборудования в один клик
// (Этап 6 ТЗ «Новый дизайн», п. 3): CSV для таблиц и Excel, XLSX
// с двумя листами («Оборудование», «Программы»). XLSX собирается
// минимально средствами archive/zip + XML — без внешних зависимостей.

import (
	"archive/zip"
	"bytes"
	"fmt"
	"strings"
)

// csvQuote экранирует поле для CSV с разделителем «;» (Excel RU).
func csvQuote(v string) string {
	v = strings.ReplaceAll(v, "\"", "\"\"")
	if strings.ContainsAny(v, ";\"\n\r") {
		return "\"" + v + "\""
	}
	return v
}

// invCSVRows — строки паспорта: секция «Оборудование» + таблица дисков.
func invCSVRows(s *InvSnapshot) []string {
	rows := []string{
		"Паспорт оборудования;RemoteAdmin",
		"Хост;" + csvQuote(s.Host),
		"Дата снимка;" + csvQuote(s.Time),
		"",
		"Параметр;Значение",
		"Операционная система;" + csvQuote(s.OS),
		"Ядро;" + csvQuote(s.Kernel),
		"Производитель;" + csvQuote(s.Vendor),
		"Модель;" + csvQuote(s.Product),
		"CPU;" + csvQuote(s.CPUModel),
		fmt.Sprintf("Ядер CPU;%d", s.Cores),
		fmt.Sprintf("RAM, МБ;%d", s.RAMMB),
		fmt.Sprintf("Swap, МБ;%d", s.SwapMB),
		"",
		"Файловая система;Размер;Занято;Свободно;Занято %;Точка монтирования",
	}
	for _, d := range s.Disks {
		rows = append(rows, strings.Join([]string{
			csvQuote(d.FS), csvQuote(d.Size), csvQuote(d.Used),
			csvQuote(d.Avail), csvQuote(d.Use), csvQuote(d.Mount),
		}, ";"))
	}
	return rows
}

// invExportCSV собирает CSV с BOM (Excel распознаёт UTF-8 без настроек).
func invExportCSV(s *InvSnapshot) []byte {
	var b bytes.Buffer
	b.WriteString("\uFEFF") // BOM
	for _, r := range invCSVRows(s) {
		b.WriteString(r)
		b.WriteString("\r\n")
	}
	// список ПО — вторым блоком, чтобы паспорт был полным
	if len(s.Packages) > 0 {
		b.WriteString("\r\n")
		b.WriteString("Установленное ПО (позиций: " + fmt.Sprint(len(s.Packages)) + ");Версия\r\n")
		for _, p := range s.Packages {
			b.WriteString(csvQuote(p.Name) + ";" + csvQuote(p.Ver) + "\r\n")
		}
	}
	return b.Bytes()
}

// ---------- минимальный XLSX ----------

// xlsxEscape — экранирование для XML-значений.
func xlsxEscape(s string) string {
	r := strings.NewReplacer(
		"&", "&amp;", "<", "&lt;", ">", "&gt;",
		"\"", "&quot;", "'", "&apos;",
	)
	return r.Replace(s)
}

// xlsxColName — имя колонки A, B, C… для ссылок в ячейках.
func xlsxColName(n int) string {
	s := ""
	for n > 0 {
		n--
		s = string(rune('A'+n%26)) + s
		n /= 26
	}
	return s
}

// xlsxSheetXML собирает лист из строк (каждая строка — набор ячеек-строк).
func xlsxSheetXML(rows [][]string) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>`)
	for ri, row := range rows {
		b.WriteString(`<row r="` + fmt.Sprint(ri+1) + `">`)
		for ci, cell := range row {
			ref := xlsxColName(ci+1) + fmt.Sprint(ri+1)
			b.WriteString(`<c r="` + ref + `" t="inlineStr"><is><t xml:space="preserve">` +
				xlsxEscape(cell) + `</t></is></c>`)
		}
		b.WriteString(`</row>`)
	}
	b.WriteString(`</sheetData></worksheet>`)
	return b.String()
}

// invExportXLSX собирает книгу с двумя листами: «Оборудование» и
// «Программы». Возвращает готовый файл.
func invExportXLSX(s *InvSnapshot) ([]byte, error) {
	// лист 1: паспорт + диски
	hw := [][]string{
		{"Паспорт оборудования", "RemoteAdmin"},
		{"Хост", s.Host},
		{"Дата снимка", s.Time},
		{},
		{"Параметр", "Значение"},
		{"Операционная система", s.OS},
		{"Ядро", s.Kernel},
		{"Производитель", s.Vendor},
		{"Модель", s.Product},
		{"CPU", s.CPUModel},
		{"Ядер CPU", fmt.Sprint(s.Cores)},
		{"RAM, МБ", fmt.Sprint(s.RAMMB)},
		{"Swap, МБ", fmt.Sprint(s.SwapMB)},
		{},
		{"Файловая система", "Размер", "Занято", "Свободно", "Занято %", "Точка монтирования"},
	}
	for _, d := range s.Disks {
		hw = append(hw, []string{d.FS, d.Size, d.Used, d.Avail, d.Use, d.Mount})
	}
	// лист 2: ПО
	sw := [][]string{{"Название", "Версия"}}
	for _, p := range s.Packages {
		sw = append(sw, []string{p.Name, p.Ver})
	}

	files := map[string]string{
		"[Content_Types].xml": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">
<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>
<Default Extension="xml" ContentType="application/xml"/>
<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>
<Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>
<Override PartName="/xl/worksheets/sheet2.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>
</Types>`,
		"_rels/.rels": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/>
</Relationships>`,
		"xl/workbook.xml": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">
<sheets>
<sheet name="Оборудование" sheetId="1" r:id="rId1"/>
<sheet name="Программы" sheetId="2" r:id="rId2"/>
</sheets>
</workbook>`,
		"xl/_rels/workbook.xml.rels": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/>
<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet2.xml"/>
</Relationships>`,
		"xl/worksheets/sheet1.xml": xlsxSheetXML(hw),
		"xl/worksheets/sheet2.xml": xlsxSheetXML(sw),
	}

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	names := []string{
		"[Content_Types].xml", "_rels/.rels", "xl/workbook.xml",
		"xl/_rels/workbook.xml.rels", "xl/worksheets/sheet1.xml",
		"xl/worksheets/sheet2.xml",
	}
	for _, n := range names {
		w, err := zw.Create(n)
		if err != nil {
			return nil, err
		}
		if _, err := w.Write([]byte(files[n])); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
