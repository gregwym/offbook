import { deflateSync } from 'node:zlib'

// Builds a valid synthetic PDF. Page 1 has selectable text; page 2 has only a
// grayscale raster image (no text layer). padBytes adds a PDF comment so the
// upload can exceed nginx's default 1 MiB body limit while staying valid.
export function syntheticHybridPDF({ padBytes = 0 } = {}) {
  const objects = new Map()
  const page1 = Buffer.from('BT /F1 12 Tf 72 720 Td (Example Bank Statement) Tj 0 -20 Td (05/15 Coffee -4.50 Balance 95.50) Tj ET\n', 'latin1')
  const page2 = Buffer.from('q 400 0 0 200 72 500 cm /Im1 Do Q\n', 'latin1')
  const pixels = Buffer.alloc(64 * 64, 180)
  const image = deflateSync(pixels)

  objects.set(1, Buffer.from('<< /Type /Catalog /Pages 2 0 R >>', 'latin1'))
  objects.set(2, Buffer.from('<< /Type /Pages /Kids [3 0 R 4 0 R] /Count 2 >>', 'latin1'))
  objects.set(3, Buffer.from('<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 7 0 R >> >> /Contents 5 0 R >>', 'latin1'))
  objects.set(4, Buffer.from('<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /XObject << /Im1 8 0 R >> >> /Contents 6 0 R >>', 'latin1'))
  objects.set(5, Buffer.concat([Buffer.from(`<< /Length ${page1.length} >>\nstream\n`, 'latin1'), page1, Buffer.from('endstream', 'latin1')]))
  objects.set(6, Buffer.concat([Buffer.from(`<< /Length ${page2.length} >>\nstream\n`, 'latin1'), page2, Buffer.from('endstream', 'latin1')]))
  objects.set(7, Buffer.from('<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>', 'latin1'))
  objects.set(8, Buffer.concat([
    Buffer.from(`<< /Type /XObject /Subtype /Image /Width 64 /Height 64 /ColorSpace /DeviceGray /BitsPerComponent 8 /Filter /FlateDecode /Length ${image.length} >>\nstream\n`, 'latin1'),
    image,
    Buffer.from('\nendstream', 'latin1'),
  ]))

  const chunks = [Buffer.from('%PDF-1.4\n%\xE2\xE3\xCF\xD3\n', 'latin1')]
  let length = chunks[0].length
  const offsets = []
  for (let id = 1; id <= 8; id++) {
    const header = Buffer.from(`${id} 0 obj\n`, 'latin1')
    const footer = Buffer.from('\nendobj\n', 'latin1')
    offsets[id] = length + header.length
    chunks.push(header, objects.get(id), footer)
    length += header.length + objects.get(id).length + footer.length
  }
  if (padBytes > 0) {
    const marker = Buffer.from(`%${'S'.repeat(Math.max(0, padBytes - 2))}\n`, 'latin1')
    chunks.push(marker)
    length += marker.length
  }
  const xrefOffset = length
  let xref = `xref\n0 9\n0000000000 65535 f \n`
  for (let id = 1; id <= 8; id++) xref += `${String(offsets[id]).padStart(10, '0')} 00000 n \n`
  xref += `trailer\n<< /Size 9 /Root 1 0 R >>\nstartxref\n${xrefOffset}\n%%EOF\n`
  chunks.push(Buffer.from(xref, 'latin1'))
  return Buffer.concat(chunks)
}

// syntheticLongPDF prints the same number of lines on every page, as the mock's
// long mode answers them.
export function syntheticLongPDF({ pages, rows }) {
  return syntheticTextPDF(Array.from({ length: pages }, (_, i) => [`Example Bank Statement, page ${i + 1}`,
    ...Array.from({ length: rows }, (_, n) => `05/${String(n + 1).padStart(2, '0')} Shop ${i + 1}-${n + 1} -1.25`)]))
}

// syntheticTextPDF prints each list of lines on a page of its own.
export function syntheticTextPDF(pages) {
  const objects = ['<< /Type /Catalog /Pages 2 0 R >>',
    `<< /Type /Pages /Kids [${pages.map((_, i) => `${4 + 2 * i} 0 R`).join(' ')}] /Count ${pages.length} >>`,
    '<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>']
  for (const lines of pages) {
    const text = `BT /F1 11 Tf 72 730 Td ${lines.map((line) => `(${line.replace(/[\\()]/g, '\\$&')}) Tj 0 -18 Td`).join(' ')} ET`
    objects.push(`<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 3 0 R >> >> /Contents ${objects.length + 2} 0 R >>`,
      `<< /Length ${text.length} >>\nstream\n${text}\nendstream`)
  }
  let out = '%PDF-1.4\n'
  const offsets = objects.map((body, i) => {
    const at = out.length
    out += `${i + 1} 0 obj\n${body}\nendobj\n`
    return at
  })
  const xref = out.length
  out += `xref\n0 ${objects.length + 1}\n0000000000 65535 f \n${offsets.map((at) => `${String(at).padStart(10, '0')} 00000 n \n`).join('')}`
  out += `trailer\n<< /Size ${objects.length + 1} /Root 1 0 R >>\nstartxref\n${xref}\n%%EOF\n`
  return Buffer.from(out, 'latin1')
}

// Minimal synthetic PNG bytes accepted by the app's photo path. The mock
// provider never decodes images, so only valid bytes and MIME matter here.
export function syntheticPhoto(label) {
  return Buffer.concat([Buffer.from('\x89PNG\r\n\x1a\n', 'latin1'), Buffer.from(`qa-synthetic-${label}`, 'utf8')])
}
