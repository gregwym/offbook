package ingestion

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

var (
	ErrEncryptedPDF        = errors.New("this PDF is password protected")
	ErrInvalidPDF          = errors.New("this file is not a readable PDF")
	ErrPDFToolsUnavailable = errors.New("PDF tools are not available in this server image")

	errPageCountMismatch = errors.New("pdftotext page count differs from pdfinfo")
)

type pdfWord struct {
	x, y float64
	text string
}

type PDFLine struct {
	Y    float64
	Text string
}

type PDFPage struct {
	Number int
	Width  int
	Height int
	Text   string
	Lines  []PDFLine
}

type PDFAnalysis struct {
	Pages []PDFPage
}

type localNote func(step, kind string)

// AnalyzePDF runs the bundled poppler tools on a local file. It never calls a
// model: page count and word coordinates come from the original bytes. The
// text layer is only a helper: pdfinfo decides the page count, and a page whose
// text cannot be read safely is returned with no text. Only a file that pdfinfo
// cannot read at all is refused.
func AnalyzePDF(path string) (*PDFAnalysis, error) {
	return analyzePDF(path, nil)
}

func analyzePDF(path string, note localNote) (*PDFAnalysis, error) {
	report := func(step, kind string) {
		if note != nil {
			note(step, kind)
		}
	}
	if _, err := exec.LookPath("pdfinfo"); err != nil {
		report("pdfinfo", errorKind(err))
		return nil, ErrPDFToolsUnavailable
	}
	info, err := exec.Command("pdfinfo", path).CombinedOutput()
	if err != nil {
		low := strings.ToLower(string(info))
		if strings.Contains(low, "password") || strings.Contains(low, "encrypted") {
			report("pdfinfo", errorKind(ErrEncryptedPDF))
			return nil, ErrEncryptedPDF
		}
		report("pdfinfo", errorKind(err))
		return nil, ErrInvalidPDF
	}
	pages := 0
	for _, line := range strings.Split(string(info), "\n") {
		if strings.HasPrefix(line, "Pages:") {
			pages, _ = strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "Pages:")))
		}
	}
	if pages <= 0 {
		report("pdfinfo", "page_count_missing")
		return nil, ErrInvalidPDF
	}
	textOnlyImages := func(step, kind string) *PDFAnalysis {
		report(step, kind)
		return &PDFAnalysis{Pages: blankPages(pages)}
	}
	if _, err := exec.LookPath("pdftotext"); err != nil {
		return textOnlyImages("pdftotext", errorKind(err)), nil
	}
	cmd := exec.Command("pdftotext", "-bbox", "-enc", "UTF-8", path, "-")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		low := strings.ToLower(stderr.String())
		if strings.Contains(low, "password") || strings.Contains(low, "encrypted") {
			report("pdftotext", errorKind(ErrEncryptedPDF))
			return nil, ErrEncryptedPDF
		}
		return textOnlyImages("pdftotext", errorKind(err)), nil
	}
	parsed, degraded, err := parseBBoxPages(stdout.Bytes(), pages)
	if err != nil {
		return textOnlyImages("parse", errorKind(err)), nil
	}
	for _, kind := range degraded {
		report("text_layer", kind)
	}
	return &PDFAnalysis{Pages: parsed}, nil
}

func blankPages(n int) []PDFPage {
	pages := make([]PDFPage, n)
	for i := range pages {
		pages[i] = PDFPage{Number: i + 1}
	}
	return pages
}

func errorKind(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ErrEncryptedPDF):
		return "encrypted_pdf"
	case errors.Is(err, ErrInvalidPDF):
		return "invalid_pdf"
	case errors.Is(err, ErrPDFToolsUnavailable):
		return "pdf_tools_unavailable"
	case errors.Is(err, ErrUnsupportedMediaType):
		return "unsupported_media_type"
	case errors.Is(err, errPageCountMismatch):
		return "page_count_mismatch"
	case errors.Is(err, exec.ErrNotFound):
		return "exec.ErrNotFound"
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return "*exec.ExitError"
	}
	var syntaxErr *xml.SyntaxError
	if errors.As(err, &syntaxErr) {
		return "*xml.SyntaxError"
	}
	var pathErr *os.PathError
	if errors.As(err, &pathErr) {
		return "*os.PathError"
	}
	return fmt.Sprintf("%T", err)
}

// parseBBoxPages parses the XML pages of `pdftotext -bbox`. A page whose text
// contains a character XML cannot carry is left without text; the other pages
// keep theirs. A structural parse error or a page count that disagrees with
// pdfinfo fails the whole text layer, which the caller replaces with blank
// pages.
func parseBBoxPages(raw []byte, want int) ([]PDFPage, []string, error) {
	fragments := splitPageFragments(raw)
	if len(fragments) != want {
		return nil, nil, fmt.Errorf("%w: pdftotext printed %d pages, pdfinfo reports %d", errPageCountMismatch, len(fragments), want)
	}
	pages := make([]PDFPage, 0, want)
	var degraded []string
	for i, fragment := range fragments {
		if !validXMLText(fragment) {
			w, h := pageSize(fragment)
			pages = append(pages, PDFPage{Number: i + 1, Width: w, Height: h})
			degraded = append(degraded, errorKind(&xml.SyntaxError{Msg: "illegal character in text layer"}))
			continue
		}
		page, err := parsePageFragment(fragment)
		if err != nil {
			if illegalXMLCharacter(err) {
				w, h := pageSize(fragment)
				pages = append(pages, PDFPage{Number: i + 1, Width: w, Height: h})
				degraded = append(degraded, errorKind(err))
				continue
			}
			return nil, nil, err
		}
		page.Number = i + 1
		pages = append(pages, page)
	}
	return pages, degraded, nil
}

func splitPageFragments(raw []byte) [][]byte {
	lower := asciiLower(raw)
	var out [][]byte
	for pos := 0; pos < len(lower); {
		start := findTag(lower, pos, []byte("<page"))
		if start < 0 {
			break
		}
		openEnd := bytes.IndexByte(lower[start:], '>')
		if openEnd < 0 {
			break
		}
		openEnd += start
		closeStart := findTag(lower, openEnd+1, []byte("</page"))
		if closeStart < 0 {
			break
		}
		closeEnd := bytes.IndexByte(lower[closeStart:], '>')
		if closeEnd < 0 {
			break
		}
		closeEnd += closeStart
		out = append(out, raw[start:closeEnd+1])
		pos = closeEnd + 1
	}
	return out
}

// asciiLower folds only ASCII letters so byte offsets stay aligned with raw.
// bytes.ToLower can change the byte length of non-ASCII or invalid UTF-8 input.
func asciiLower(raw []byte) []byte {
	lower := make([]byte, len(raw))
	for i, b := range raw {
		if b >= 'A' && b <= 'Z' {
			b += 'a' - 'A'
		}
		lower[i] = b
	}
	return lower
}

// findTag finds needle followed by whitespace or '>', so that <pages> does not
// count as <page>.
func findTag(lower []byte, from int, needle []byte) int {
	for from < len(lower) {
		i := bytes.Index(lower[from:], needle)
		if i < 0 {
			return -1
		}
		i += from
		next := i + len(needle)
		if next < len(lower) {
			switch lower[next] {
			case '>', ' ', '\t', '\n', '\r', '/':
				return i
			}
		}
		from = next
	}
	return -1
}

func parsePageFragment(fragment []byte) (PDFPage, error) {
	pages, err := parseBBox(bytes.NewReader(fragment))
	if err != nil {
		return PDFPage{}, err
	}
	if len(pages) != 1 {
		return PDFPage{}, errors.New("pdftotext page fragment did not hold one page")
	}
	return pages[0], nil
}

func validXMLText(b []byte) bool {
	for len(b) > 0 {
		r, size := utf8.DecodeRune(b)
		if r == utf8.RuneError && size == 1 {
			return false
		}
		if !isXMLChar(r) {
			return false
		}
		b = b[size:]
	}
	return true
}

// isXMLChar matches XML 1.0's Char production.
func isXMLChar(r rune) bool {
	return r == 0x9 || r == 0xA || r == 0xD ||
		r >= 0x20 && r <= 0xD7FF ||
		r >= 0xE000 && r <= 0xFFFD ||
		r >= 0x10000 && r <= 0x10FFFF
}

func illegalXMLCharacter(err error) bool {
	var syntaxErr *xml.SyntaxError
	return errors.As(err, &syntaxErr) && strings.Contains(strings.ToLower(syntaxErr.Msg), "illegal character")
}

func pageSize(fragment []byte) (int, int) {
	dec := xml.NewDecoder(bytes.NewReader(fragment))
	dec.Strict = false
	tok, err := dec.Token()
	if err != nil {
		return 0, 0
	}
	start, ok := tok.(xml.StartElement)
	if !ok {
		return 0, 0
	}
	return pageDimensions(start)
}

func pageDimensions(t xml.StartElement) (int, int) {
	var w, h int
	for _, a := range t.Attr {
		switch strings.ToLower(a.Name.Local) {
		case "width":
			f, _ := strconv.ParseFloat(a.Value, 64)
			w = int(f + 0.5)
		case "height":
			f, _ := strconv.ParseFloat(a.Value, 64)
			h = int(f + 0.5)
		}
	}
	return w, h
}

func parseBBox(r io.Reader) ([]PDFPage, error) {
	dec := xml.NewDecoder(r)
	dec.Strict = false
	var pages []PDFPage
	var cur *PDFPage
	var words []pdfWord
	flushLines := func() {
		if cur == nil {
			return
		}
		sort.SliceStable(words, func(i, j int) bool {
			if words[i].y != words[j].y {
				return words[i].y < words[j].y
			}
			return words[i].x < words[j].x
		})
		var lines []PDFLine
		for _, w := range words {
			placed := false
			for i := range lines {
				if abs(lines[i].Y-w.y) <= 2.5 {
					lines[i].Text += " " + w.text
					placed = true
					break
				}
			}
			if !placed {
				lines = append(lines, PDFLine{Y: w.y, Text: w.text})
			}
		}
		sort.SliceStable(lines, func(i, j int) bool { return lines[i].Y < lines[j].Y })
		var texts []string
		for i := range lines {
			lines[i].Text = strings.TrimSpace(lines[i].Text)
			if lines[i].Text != "" {
				texts = append(texts, lines[i].Text)
			}
		}
		cur.Lines = lines
		cur.Text = strings.Join(texts, "\n")
		words = nil
	}
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch strings.ToLower(t.Name.Local) {
			case "page":
				if cur != nil {
					flushLines()
					pages = append(pages, *cur)
				}
				p := PDFPage{Number: len(pages) + 1}
				p.Width, p.Height = pageDimensions(t)
				cur = &p
			case "word":
				if cur == nil {
					continue
				}
				var w pdfWord
				for _, a := range t.Attr {
					f, _ := strconv.ParseFloat(a.Value, 64)
					switch strings.ToLower(a.Name.Local) {
					case "xmin":
						w.x = f
					case "ymin":
						w.y = f
					}
				}
				var text string
				if err := dec.DecodeElement(&text, &t); err != nil {
					return nil, err
				}
				w.text = strings.TrimSpace(text)
				if w.text != "" {
					words = append(words, w)
				}
			}
		case xml.EndElement:
			if strings.ToLower(t.Name.Local) == "page" && cur != nil {
				flushLines()
				pages = append(pages, *cur)
				cur = nil
			}
		}
	}
	if cur != nil {
		flushLines()
		pages = append(pages, *cur)
	}
	return pages, nil
}

func abs(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}

// RenderPDFPages converts every page to a PNG at 150 dpi. It is used only for
// compatible image endpoints and Ollama; official OpenAI/Claude get the
// original PDF bytes and never call this function.
func RenderPDFPages(path, dir string) ([][]byte, error) {
	info, err := AnalyzePDF(path)
	if err != nil {
		return nil, err
	}
	return renderPDFPages(path, dir, len(info.Pages))
}

func renderPDFPages(path, dir string, pages int) ([][]byte, error) {
	if _, err := exec.LookPath("pdftoppm"); err != nil {
		return nil, ErrPDFToolsUnavailable
	}
	images := make([][]byte, 0, pages)
	for i := 1; i <= pages; i++ {
		prefix := filepath.Join(dir, fmt.Sprintf("page-%04d", i))
		cmd := exec.Command("pdftoppm", "-r", "150", "-f", strconv.Itoa(i), "-l", strconv.Itoa(i), "-singlefile", "-png", path, prefix)
		if _, err := cmd.CombinedOutput(); err != nil {
			_ = os.Remove(prefix + ".png")
			return nil, ErrPDFToolsUnavailable
		}
		data, err := os.ReadFile(prefix + ".png")
		_ = os.Remove(prefix + ".png")
		if err != nil || len(data) == 0 {
			return nil, ErrInvalidPDF
		}
		images = append(images, data)
	}
	return images, nil
}
