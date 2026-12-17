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
)

var (
	ErrEncryptedPDF        = errors.New("this PDF is password protected")
	ErrInvalidPDF          = errors.New("this file is not a readable PDF")
	ErrPDFToolsUnavailable = errors.New("PDF tools are not available in this server image")
)

type PDFWord struct {
	XMin, YMin, XMax, YMax float64
	Text                   string
}

type PDFLine struct {
	Y     float64
	X     float64
	Text  string
	Words []PDFWord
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

// AnalyzePDF runs the bundled poppler tools on a local file. It never calls a
// model: page count and word coordinates come from the original bytes.
func AnalyzePDF(path string) (*PDFAnalysis, error) {
	if _, err := exec.LookPath("pdfinfo"); err != nil {
		return nil, ErrPDFToolsUnavailable
	}
	if _, err := exec.LookPath("pdftotext"); err != nil {
		return nil, ErrPDFToolsUnavailable
	}
	info, err := exec.Command("pdfinfo", path).CombinedOutput()
	if err != nil {
		low := strings.ToLower(string(info))
		if strings.Contains(low, "password") || strings.Contains(low, "encrypted") {
			return nil, ErrEncryptedPDF
		}
		return nil, ErrInvalidPDF
	}
	pages := 0
	for _, line := range strings.Split(string(info), "\n") {
		if strings.HasPrefix(line, "Pages:") {
			pages, _ = strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "Pages:")))
		}
	}
	if pages <= 0 {
		return nil, ErrInvalidPDF
	}
	cmd := exec.Command("pdftotext", "-bbox", "-enc", "UTF-8", path, "-")
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, ErrPDFToolsUnavailable
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, ErrPDFToolsUnavailable
	}
	parsed, parseErr := parseBBox(out)
	_ = out.Close()
	waitErr := cmd.Wait()
	if waitErr != nil {
		low := strings.ToLower(stderr.String())
		if strings.Contains(low, "password") || strings.Contains(low, "encrypted") {
			return nil, ErrEncryptedPDF
		}
		return nil, ErrInvalidPDF
	}
	if parseErr != nil {
		return nil, ErrInvalidPDF
	}
	if len(parsed) != pages {
		// The document's own page count is authoritative. A mismatch means
		// the local tools disagreed and the agent cannot prove page coverage.
		return nil, ErrInvalidPDF
	}
	return &PDFAnalysis{Pages: parsed}, nil
}

func parseBBox(r io.Reader) ([]PDFPage, error) {
	dec := xml.NewDecoder(r)
	dec.Strict = false
	var pages []PDFPage
	var cur *PDFPage
	var words []PDFWord
	flushLines := func() {
		if cur == nil {
			return
		}
		sort.SliceStable(words, func(i, j int) bool {
			if words[i].YMin != words[j].YMin {
				return words[i].YMin < words[j].YMin
			}
			return words[i].XMin < words[j].XMin
		})
		var lines []PDFLine
		for _, w := range words {
			placed := false
			for i := range lines {
				if abs(lines[i].Y-w.YMin) <= 2.5 {
					lines[i].Words = append(lines[i].Words, w)
					if w.XMin < lines[i].X {
						lines[i].X = w.XMin
					}
					lines[i].Text += " " + w.Text
					placed = true
					break
				}
			}
			if !placed {
				lines = append(lines, PDFLine{Y: w.YMin, X: w.XMin, Text: w.Text, Words: []PDFWord{w}})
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
				for _, a := range t.Attr {
					switch strings.ToLower(a.Name.Local) {
					case "width":
						f, _ := strconv.ParseFloat(a.Value, 64)
						p.Width = int(f + 0.5)
					case "height":
						f, _ := strconv.ParseFloat(a.Value, 64)
						p.Height = int(f + 0.5)
					}
				}
				cur = &p
			case "word":
				if cur == nil {
					continue
				}
				var w PDFWord
				for _, a := range t.Attr {
					f, _ := strconv.ParseFloat(a.Value, 64)
					switch strings.ToLower(a.Name.Local) {
					case "xmin":
						w.XMin = f
					case "ymin":
						w.YMin = f
					case "xmax":
						w.XMax = f
					case "ymax":
						w.YMax = f
					}
				}
				var text string
				if err := dec.DecodeElement(&text, &t); err != nil {
					return nil, err
				}
				w.Text = strings.TrimSpace(text)
				if w.Text != "" {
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
	if _, err := exec.LookPath("pdftoppm"); err != nil {
		return nil, ErrPDFToolsUnavailable
	}
	info, err := AnalyzePDF(path)
	if err != nil {
		return nil, err
	}
	pages := make([][]byte, 0, len(info.Pages))
	for i := range info.Pages {
		prefix := filepath.Join(dir, fmt.Sprintf("page-%04d", i+1))
		cmd := exec.Command("pdftoppm", "-r", "150", "-f", strconv.Itoa(i+1), "-l", strconv.Itoa(i+1), "-singlefile", "-png", path, prefix)
		if out, err := cmd.CombinedOutput(); err != nil {
			_ = os.Remove(prefix + ".png")
			_ = out
			return nil, ErrPDFToolsUnavailable
		}
		data, err := os.ReadFile(prefix + ".png")
		_ = os.Remove(prefix + ".png")
		if err != nil || len(data) == 0 {
			return nil, ErrInvalidPDF
		}
		pages = append(pages, data)
	}
	return pages, nil
}
