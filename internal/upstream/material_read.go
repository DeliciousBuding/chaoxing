package upstream

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	maxReadableMaterialBytes = 10 * 1024 * 1024
	maxUnzippedXMLBytes      = 16 * 1024 * 1024
	defaultReadMaxChars      = 32000
)

var (
	pptxSlideNumPattern = regexp.MustCompile(`^ppt/slides/slide(\d+)\.xml$`)
	xlsxSheetNumPattern = regexp.MustCompile(`^xl/worksheets/sheet(\d+)\.xml$`)
)

func isPlainTextExt(ext string) bool {
	switch ext {
	case ".txt", ".md", ".markdown", ".csv", ".tsv", ".json", ".xml", ".yaml", ".yml",
		".ini", ".conf", ".log", ".py", ".go", ".js", ".ts", ".jsx", ".tsx", ".c", ".cc",
		".cpp", ".h", ".hpp", ".java", ".rs", ".sql", ".sh", ".bat", ".ps1", ".html", ".htm", ".css", ".tex":
		return true
	}
	return false
}

func extractMaterialText(filename string, data []byte, maxChars int) (content string, format string, readable bool, truncated bool) {
	if maxChars <= 0 {
		maxChars = defaultReadMaxChars
	}
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(filename)))
	if ext == "" {
		format = "unknown"
	} else {
		format = strings.TrimPrefix(ext, ".")
	}

	var rawText string
	var err error
	switch ext {
	case ".docx":
		rawText, err = extractDOCXText(data)
		if err != nil {
			return "", format, false, false
		}
		readable = true
	case ".pptx":
		rawText, err = extractPPTXText(data)
		if err != nil {
			return "", format, false, false
		}
		readable = true
	case ".xlsx":
		rawText, err = extractXLSXText(data)
		if err != nil {
			return "", format, false, false
		}
		readable = true
	case ".pdf":
		var ok bool
		rawText, ok = extractPDFText(data)
		if !ok || strings.TrimSpace(rawText) == "" {
			return "", format, false, false
		}
		readable = true
	default:
		if isPlainTextExt(ext) && utf8.Valid(data) {
			rawText = cleanPlainText(string(data))
			readable = true
		} else {
			return "", format, false, false
		}
	}

	runes := []rune(strings.TrimSpace(rawText))
	if len(runes) > maxChars {
		return string(runes[:maxChars]) + "\n…[truncated]", format, true, true
	}
	return string(runes), format, readable, false
}

func cleanPlainText(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r == '\n' || r == '\r' || r == '\t' || r >= 32 {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func readZipEntryBounded(f *zip.File, budget *int64) ([]byte, error) {
	if *budget <= 0 {
		return nil, fault("RESPONSE_TOO_LARGE", "office archive uncompressed size exceeds limit")
	}
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	b, err := io.ReadAll(io.LimitReader(rc, *budget+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > *budget {
		return nil, fault("RESPONSE_TOO_LARGE", "office archive uncompressed size exceeds limit")
	}
	*budget -= int64(len(b))
	return b, nil
}

func extractDOCXText(data []byte) (string, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", err
	}
	budget := int64(maxUnzippedXMLBytes)
	for _, f := range zr.File {
		if f.Name != "word/document.xml" {
			continue
		}
		xmlBytes, err := readZipEntryBounded(f, &budget)
		if err != nil {
			return "", err
		}
		return parseOfficeParagraphXML(xmlBytes, "p", "t"), nil
	}
	return "", fault("UPSTREAM_SCHEMA", "word/document.xml missing")
}

func extractPPTXText(data []byte) (string, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", err
	}
	type slideEntry struct {
		num  int
		file *zip.File
	}
	slides := []slideEntry{}
	for _, f := range zr.File {
		if m := pptxSlideNumPattern.FindStringSubmatch(f.Name); m != nil {
			n, _ := strconv.Atoi(m[1])
			slides = append(slides, slideEntry{num: n, file: f})
		}
	}
	sort.Slice(slides, func(i, j int) bool { return slides[i].num < slides[j].num })
	budget := int64(maxUnzippedXMLBytes)
	parts := make([]string, 0, len(slides))
	for _, s := range slides {
		xmlBytes, err := readZipEntryBounded(s.file, &budget)
		if err != nil {
			return "", err
		}
		txt := strings.TrimSpace(parseOfficeParagraphXML(xmlBytes, "p", "t"))
		if txt != "" {
			parts = append(parts, fmt.Sprintf("--- Slide %d ---\n%s", s.num, txt))
		}
	}
	return strings.Join(parts, "\n\n"), nil
}

func extractXLSXText(data []byte) (string, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", err
	}
	budget := int64(maxUnzippedXMLBytes)
	shared := []string{}
	type sheetEntry struct {
		num  int
		file *zip.File
	}
	sheets := []sheetEntry{}
	for _, f := range zr.File {
		if f.Name == "xl/sharedStrings.xml" {
			if b, err := readZipEntryBounded(f, &budget); err == nil {
				shared = parseXLSXSharedStrings(b)
			}
		} else if m := xlsxSheetNumPattern.FindStringSubmatch(f.Name); m != nil {
			n, _ := strconv.Atoi(m[1])
			sheets = append(sheets, sheetEntry{num: n, file: f})
		}
	}
	sort.Slice(sheets, func(i, j int) bool { return sheets[i].num < sheets[j].num })
	parts := make([]string, 0, len(sheets))
	for _, s := range sheets {
		xmlBytes, err := readZipEntryBounded(s.file, &budget)
		if err != nil {
			return "", err
		}
		txt := strings.TrimSpace(parseXLSXSheetXML(xmlBytes, shared))
		if txt != "" {
			parts = append(parts, fmt.Sprintf("--- Sheet %d ---\n%s", s.num, txt))
		}
	}
	return strings.Join(parts, "\n\n"), nil
}

func parseOfficeParagraphXML(xmlBytes []byte, paraTag, textTag string) string {
	dec := xml.NewDecoder(bytes.NewReader(xmlBytes))
	var out strings.Builder
	var para strings.Builder
	inText := false
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local == textTag {
				inText = true
			} else if t.Name.Local == "tab" {
				para.WriteByte('\t')
			} else if t.Name.Local == "br" {
				para.WriteByte('\n')
			}
		case xml.EndElement:
			if t.Name.Local == textTag {
				inText = false
			} else if t.Name.Local == paraTag {
				line := strings.TrimSpace(para.String())
				if line != "" {
					if out.Len() > 0 {
						out.WriteByte('\n')
					}
					out.WriteString(line)
				}
				para.Reset()
			}
		case xml.CharData:
			if inText {
				para.Write(t)
			}
		}
	}
	if line := strings.TrimSpace(para.String()); line != "" {
		if out.Len() > 0 {
			out.WriteByte('\n')
		}
		out.WriteString(line)
	}
	return out.String()
}

func parseXLSXSharedStrings(xmlBytes []byte) []string {
	dec := xml.NewDecoder(bytes.NewReader(xmlBytes))
	out := []string{}
	var cur strings.Builder
	inSI, inT := false, false
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local == "si" {
				inSI = true
				cur.Reset()
			} else if inSI && t.Name.Local == "t" {
				inT = true
			}
		case xml.EndElement:
			if t.Name.Local == "t" {
				inT = false
			} else if t.Name.Local == "si" {
				out = append(out, cur.String())
				inSI = false
			}
		case xml.CharData:
			if inT {
				cur.Write(t)
			}
		}
	}
	return out
}

func parseXLSXSheetXML(xmlBytes []byte, shared []string) string {
	dec := xml.NewDecoder(bytes.NewReader(xmlBytes))
	var out strings.Builder
	var rowCells []string
	cellType := ""
	inV, inT := false, false
	var val strings.Builder
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "row":
				rowCells = rowCells[:0]
			case "c":
				cellType = ""
				for _, a := range t.Attr {
					if a.Name.Local == "t" {
						cellType = a.Value
					}
				}
				val.Reset()
			case "v":
				inV = true
			case "t":
				inT = true
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "v":
				inV = false
			case "t":
				inT = false
			case "c":
				s := strings.TrimSpace(val.String())
				if cellType == "s" {
					if idx, err := strconv.Atoi(s); err == nil && idx >= 0 && idx < len(shared) {
						s = shared[idx]
					}
				}
				if s != "" {
					rowCells = append(rowCells, s)
				}
			case "row":
				if len(rowCells) > 0 {
					if out.Len() > 0 {
						out.WriteByte('\n')
					}
					out.WriteString(strings.Join(rowCells, "\t"))
				}
			}
		case xml.CharData:
			if inV || inT {
				val.Write(t)
			}
		}
	}
	return out.String()
}

func (c *Client) readMaterial(ctx context.Context, a map[string]any) (any, error) {
	maxChars := number(a, "max_chars", defaultReadMaxChars)
	if maxChars < 500 || maxChars > 64000 {
		return nil, fault("INVALID_ARGUMENT", "max_chars must be 500..64000")
	}
	co, err := c.resolveCourseTriple(ctx, a)
	if err != nil {
		return nil, err
	}
	res, err := c.downloadMaterialLocked(ctx, DownloadMaterialRequest{
		CourseID: co.ID,
		ClassID:  co.ClassID,
		CPI:      co.CPI,
		DataID:   str(a, "data_id"),
	}, maxReadableMaterialBytes)
	if err != nil {
		return nil, err
	}
	content, format, readable, truncated := extractMaterialText(res.Filename, res.Content, maxChars)
	out := map[string]any{
		"data_id":    res.DataID,
		"filename":   res.Filename,
		"format":     format,
		"size_bytes": res.SizeBytes,
		"readable":   readable,
		"truncated":  truncated,
		"content":    content,
		"complete":   readable && !truncated,
		"coverage":   "single_material_text_extract",
		"fetched_at": res.FetchedAt,
	}
	if !readable {
		out["warnings"] = []string{"binary or unsupported format; use download_material to save the raw file"}
	}
	return out, nil
}
