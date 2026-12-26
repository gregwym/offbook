// Builds a small fictional stock plan statement: the PDF, and what the AI
// answers for it. No real issuer or holder data.
const COLS = [30, 100, 250, 330, 410, 480, 550, 630]

function header() {
  return [
    { 0: 'Entry Date', 1: 'Activity', 2: 'Source', 3: 'Cash', 4: 'Number of', 5: 'Share Price', 6: 'Book Value', 7: 'Market' },
    { 4: 'Shares', 7: 'Value' },
  ]
}

function row(cells) {
  return cells
}

function lines(stock, outstanding, closing, releases) {
  return [
    'Example Holder Account Summary',
    'Summary Period: 01-Jan-2025 to 31-Dec-2025',
    'Account Number: XX-123456-78',
    'Company: ACME',
    'All currencies are in US Dollars unless specified.',
    'Activity',
    ...header(),
    row({ 0: 'Stock: Cash - USD' }),
    row({ 0: '01-Jan-2025', 1: 'Opening Value', 3: '$0.00', 7: '$0.00' }),
    row({ 0: '10-Mar-2025', 1: 'Cash Transfer In', 2: 'Participant', 3: '$90.00' }),
    row({ 0: '11-Mar-2025', 1: 'Transfer out', 2: 'Participant', 3: '$-90.00' }),
    row({ 0: '31-Dec-2025', 1: 'Closing Value', 3: '$0.00', 7: '$0.00' }),
    row({ 0: `Stock: ${stock} - NYSE` }),
    row({ 0: '01-Jan-2025', 1: 'Opening Value', 3: '$0.00', 4: '0.000000', 5: '$50.00', 6: '$0.00', 7: '$0.00' }),
    row({ 0: '10-Mar-2025', 1: 'Dividend (Cash)', 2: 'Participant', 3: '$100.00' }),
    row({ 0: '10-Mar-2025', 1: 'IRS Nonresident Alien Withholding', 2: 'Participant', 3: '$-10.00' }),
    row({ 0: '10-Mar-2025', 1: 'Cash Transfer Out', 2: 'Participant', 3: '$-90.00' }),
    row({ 0: '30-Jun-2025', 1: 'ESPP Purchase', 2: 'Participant', 4: '5.000000', 7: '$250.00' }),
    ...releases.map((shares, i) => row({
      0: '15-Jul-2025', 1: `Release (RB${12345678 + i})`, 2: 'Participant', 4: `${shares}.000000`,
      7: `$${(shares * 60).toLocaleString('en-US', { minimumFractionDigits: 2 })}`,
    })),
    row({ 0: '31-Dec-2025', 1: 'Closing Value', 3: '$0.00', 4: closing, 5: '$70.00', 6: '$2,450.00', 7: '$2,450.00' }),
    'Summary of Share Units (RSU)',
    'Grant Name Market Price At Time Of Total Share Units Share Units Distributed Share Units Forfeited Share Units Outstanding',
    '2031-1-RSU-1 $10.00 200 50 0 ' + outstanding,
    '200 50 0 ' + outstanding,
  ]
}

function escapePDF(text) {
  return String(text).replace(/\\/g, '\\\\').replace(/\(/g, '\\(').replace(/\)/g, '\\)')
}

// equityStatementReading is the answer of an AI that lists every line.
export function equityStatementReading(stock = 'ACME', outstanding = '15', closing = '35.000000', releases = [30]) {
  const day = (text) => new Date(`${text} UTC`).toISOString().slice(0, 10)
  const kinds = { Opening: 'opening', Closing: 'closing', Release: 'release' }
  let security = ''
  const rows = []
  for (const cells of lines(stock, outstanding, closing, releases)) {
    if (cells[0]?.startsWith('Stock: ')) security = cells[0].slice('Stock: '.length)
    if (typeof cells === 'string' || !cells[1] || cells[0] === 'Entry Date') continue
    rows.push({
      page: 1, date: day(cells[0]), description: cells[1], activity: kinds[cells[1].split(' ')[0]] ?? 'transfer',
      table: 'activity', security, quantity: cells[4] ?? '', amount: (cells[3] ?? '').replace('$', ''),
      reference: cells[1].match(/\((RB\d+)\)/)?.[1] ?? '', confidence: 1, source_text: Object.values(cells).join(' '),
    })
  }
  return {
    statement: { account_type: 'brokerage', currency: 'USD', period_start: '2025-01-01', period_end: '2025-12-31', page_count: 1 },
    pages: [{ page: 1, kind: 'transactions', rows_count: rows.length, complete: true }],
    rows,
    positions: [{ symbol: '', name: stock, asset_kind: 'equity', quantity: closing, as_of: '2025-12-31', unvested: outstanding, confidence: 1 }],
    statement_date: '2025-12-31',
  }
}

// Another number of closing shares than 35 makes a statement that does not add up.
// releases are the shares that each grant released on the same day.
export function syntheticEquityStatementPDF(stock = 'ACME', outstanding = '15', closing = '35.000000', releases = [30]) {
  const content = []
  let y = 740
  for (const line of lines(stock, outstanding, closing, releases)) {
    if (typeof line === 'string') {
      content.push(`BT /F1 10 Tf 1 0 0 1 36 ${y} Tm (${escapePDF(line)}) Tj ET`)
    } else {
      for (const [col, text] of Object.entries(line)) {
        content.push(`BT /F1 9 Tf 1 0 0 1 ${COLS[Number(col)]} ${y} Tm (${escapePDF(text)}) Tj ET`)
      }
    }
    y -= 14
  }
  const stream = Buffer.from(content.join('\n') + '\n', 'latin1')
  const objects = new Map()
  objects.set(1, Buffer.from('<< /Type /Catalog /Pages 2 0 R >>', 'latin1'))
  objects.set(2, Buffer.from('<< /Type /Pages /Kids [3 0 R] /Count 1 >>', 'latin1'))
  objects.set(3, Buffer.from('<< /Type /Page /Parent 2 0 R /MediaBox [0 0 720 792] /Resources << /Font << /F1 5 0 R >> >> /Contents 4 0 R >>', 'latin1'))
  objects.set(4, Buffer.concat([Buffer.from(`<< /Length ${stream.length} >>\nstream\n`, 'latin1'), stream, Buffer.from('endstream', 'latin1')]))
  objects.set(5, Buffer.from('<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>', 'latin1'))

  const chunks = [Buffer.from('%PDF-1.4\n%\xE2\xE3\xCF\xD3\n', 'latin1')]
  let length = chunks[0].length
  const offsets = []
  for (let id = 1; id <= 5; id++) {
    const headerBuf = Buffer.from(`${id} 0 obj\n`, 'latin1')
    const footer = Buffer.from('\nendobj\n', 'latin1')
    offsets[id] = length
    chunks.push(headerBuf, objects.get(id), footer)
    length += headerBuf.length + objects.get(id).length + footer.length
  }
  const xrefOffset = length
  let xref = 'xref\n0 6\n0000000000 65535 f \n'
  for (let id = 1; id <= 5; id++) xref += `${String(offsets[id]).padStart(10, '0')} 00000 n \n`
  xref += `trailer\n<< /Size 6 /Root 1 0 R >>\nstartxref\n${xrefOffset}\n%%EOF\n`
  chunks.push(Buffer.from(xref, 'latin1'))
  return Buffer.concat(chunks)
}
