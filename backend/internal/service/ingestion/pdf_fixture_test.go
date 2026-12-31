package ingestion

import (
	"bytes"
	"fmt"
	"strings"
)

// pdfBuilder writes a small, valid synthetic PDF with the given objects. Each
// object is numbered by the order of the list, starting at 1.
type pdfBuilder struct {
	objects []string
}

func (p *pdfBuilder) add(body string) int {
	p.objects = append(p.objects, body)
	return len(p.objects)
}

func (p *pdfBuilder) bytes() []byte {
	return p.bytesWithHeader("%PDF-1.4\n")
}

func (p *pdfBuilder) bytesWithHeader(header string) []byte {
	var out bytes.Buffer
	out.WriteString(header)
	offsets := make([]int, len(p.objects))
	for i, body := range p.objects {
		offsets[i] = out.Len()
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", i+1, body)
	}
	xref := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(p.objects)+1)
	for _, at := range offsets {
		fmt.Fprintf(&out, "%010d 00000 n \n", at)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(p.objects)+1, xref)
	return out.Bytes()
}

func pdfEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `(`, `\(`, `)`, `\)`).Replace(s)
}

func pdfTextStream(lines []string) string {
	var b strings.Builder
	b.WriteString("BT /F1 11 Tf 72 730 Td ")
	for i, line := range lines {
		if i > 0 {
			b.WriteString("0 -18 Td ")
		}
		fmt.Fprintf(&b, "(%s) Tj ", pdfEscape(line))
	}
	b.WriteString("ET")
	return b.String()
}

// normalTwoPagePDF has two pages of ordinary Helvetica text.
func normalTwoPagePDF() []byte {
	return normalTwoPagePDFWithHeader("%PDF-1.4\n")
}

func normalTwoPagePDFWithHeader(header string) []byte {
	p := &pdfBuilder{}
	// Reserve object numbers: 1 catalog, 2 pages, 3 font.
	p.add("")
	p.add("")
	font := p.add("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
	_ = font
	var kids []string
	for _, lines := range [][]string{
		{"Example Bank Statement", "05/15 Coffee -4.50 Balance 95.50"},
		{"Closing balance 95.50"},
	} {
		stream := pdfTextStream(lines)
		content := p.add(fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream), stream))
		page := p.add(fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R >>", content))
		kids = append(kids, fmt.Sprintf("%d 0 R", page))
	}
	p.objects[0] = "<< /Type /Catalog /Pages 2 0 R >>"
	p.objects[1] = fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), len(kids))
	return p.bytesWithHeader(header)
}

// badTextLayerPDF has two pages. Its font maps the letter A to U+0003, an XML
// character that cannot appear in the bbox text layer. Page 1 prints A, so its
// text layer is unusable; page 2 never prints it and stays readable.
func badTextLayerPDF() []byte {
	const cmap = `/CIDInit /ProcSet findresource begin
12 dict begin
begincmap
/CIDSystemInfo << /Registry (Adobe) /Ordering (UCS) /Supplement 0 >> def
/CMapName /Adobe-Identity-UCS def
/CMapType 2 def
1 begincodespacerange
<00> <FF>
endcodespacerange
2 beginbfchar
<41> <0003>
<42> <0042>
endbfchar
endcmap
CMapName currentdict /CMap defineresource pop
end
`
	p := &pdfBuilder{}
	p.add("")
	p.add("")
	toUnicode := p.add(fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(cmap), cmap))
	p.add(fmt.Sprintf("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /ToUnicode %d 0 R >>", toUnicode))
	var kids []string
	for _, lines := range [][]string{
		{"AAAA Secret text", "05/15 Coffee -4.50"},
		{"BBBB Good page", "05/16 Books -12.00"},
	} {
		stream := pdfTextStream(lines)
		content := p.add(fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream), stream))
		page := p.add(fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 4 0 R >> >> /Contents %d 0 R >>", content))
		kids = append(kids, fmt.Sprintf("%d 0 R", page))
	}
	p.objects[0] = "<< /Type /Catalog /Pages 2 0 R >>"
	p.objects[1] = fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), len(kids))
	return p.bytes()
}
