#!/usr/bin/env node
// Isolated synthetic AI receiver for QA journeys. It never talks to a real
// provider and only serves deterministic OpenAI-compatible extraction replies.
import http from 'node:http'

const port = Number(process.env.PORT ?? 8099)
let delayMs = 0
// What the next statements read as, instead of the default one.
let statement = null
// A queue of statements for one call each, in order.
let statements = []
// A long statement: rows printed on each page, and how many one reply can list
// before it is cut off. See syntheticLongPDF.
let long = null
// Which rows of a statement that was read in parts tell an event twice.
let repeats = []
let csvMapping = null
let csvActivities = null
let csvAssets = null
let csvSame = null
let requests = []

function sendJSON(res, status, body) {
  const raw = JSON.stringify(body)
  res.writeHead(status, { 'content-type': 'application/json', 'content-length': Buffer.byteLength(raw) })
  res.end(raw)
}

// askedPages reads which pages a request for one part of a statement wants.
function askedPages(body, pages) {
  const user = JSON.stringify(body?.messages?.[1]?.content ?? '')
  const match = user.match(/cover only pages? (\d+)(?: to (\d+))?/)
  if (!match) return { first: 1, last: pages, facts: true }
  return { first: Number(match[1]), last: Number(match[2] ?? match[1]), facts: user.includes('from the whole document') }
}

function longReply(body) {
  const user = JSON.stringify(body?.messages?.[1]?.content ?? '')
  const pages = Number(user.match(/This statement has (\d+) pages/)?.[1] ?? 1)
  const { first, last, facts } = askedPages(body, pages)
  const rows = []
  const cards = []
  for (let page = first; page <= last; page++) {
    cards.push({ page, kind: 'transactions', rows_count: long.rows, complete: true })
    for (let n = 1; n <= long.rows; n++) {
      const day = String(n).padStart(2, '0')
      rows.push({ date: `2026-05-${day}`, amount: '-1.25', description: `Shop ${page}-${n}`, confidence: 0.95, page, source_text: `05/${day} Shop ${page}-${n} -1.25` })
    }
  }
  if (rows.length > (long.max_rows ?? Infinity)) {
    return { choices: [{ finish_reason: 'length', message: { role: 'assistant', content: '{"rows":[' } }] }
  }
  const net = -1.25 * pages * long.rows
  const inner = { pages: cards, rows, ...(facts && {
    statement: { institution: 'Example Bank', account_type: 'checking', currency: 'USD', page_count: pages, period_start: '2026-05-01', period_end: '2026-05-31' },
    summary: { opening: '1000.00', net: net.toFixed(2), closing: (1000 + net).toFixed(2) },
  }) }
  return { choices: [{ finish_reason: 'stop', message: { role: 'assistant', content: JSON.stringify(inner) } }] }
}

// partReply gives the rows of the pages that the request asks for.
function partReply(body, chosen) {
  const { first, last, facts } = askedPages(body, chosen.statement.page_count)
  const asked = ({ page }) => page >= first && page <= last
  const inner = { ...(facts && chosen), pages: chosen.pages.filter(asked), rows: chosen.rows.filter(asked) }
  return { choices: [{ finish_reason: 'stop', message: { role: 'assistant', content: JSON.stringify(inner) } }] }
}

function extractionReply(body) {
  const content = body?.messages?.[1]?.content
  // The request that compares the rows of all parts.
  if (JSON.stringify(content ?? '').includes('{\\"repeats\\"')) {
    return { choices: [{ finish_reason: 'stop', message: { role: 'assistant', content: JSON.stringify({ repeats }) } }] }
  }
  if (long) return longReply(body)
  let pages = 1
  if (Array.isArray(content)) {
    for (const part of content) {
      if (part?.type !== 'text' || typeof part.text !== 'string') continue
      for (const match of part.text.matchAll(/Page (\d+) image\./g)) {
        pages = Math.max(pages, Number(match[1]))
      }
    }
  }
  const pageMetadata = Array.from({ length: pages }, (_, index) => ({
    page: index + 1,
    kind: index === 0 ? 'transactions' : 'summary',
    rows_count: index === 0 ? 1 : 0,
    complete: true,
  }))
  const chosen = statements.length > 0 ? statements.shift() : statement
  if (chosen?.statement.page_count > 1) return partReply(body, chosen)
  const inner = chosen ?? {
    statement: {
      institution: 'Example Bank', account_type: 'checking', currency: 'USD', page_count: pages,
      period_start: '2026-05-01', period_end: '2026-05-31',
    },
    pages: pageMetadata,
    rows: [{
      date: '2026-05-15', amount: '-4.50', description: 'Coffee', confidence: 0.95,
      page: 1, source_text: '05/15 Coffee -4.50',
    }],
    summary: { opening: '100.00', net: '-4.50', closing: '95.50' },
  }
  return {
    choices: [{
      finish_reason: 'stop',
      message: { role: 'assistant', content: JSON.stringify(inner) },
    }],
  }
}

// A model answers for every open line, with "" when it cannot tell.
function csvLineAnswers(content) {
  const given = csvActivities ?? []
  const { open_lines: open } = JSON.parse(content.slice(content.indexOf('{')))
  return [...given, ...open.filter(({ line }) => !given.some((a) => a.line === line)).map(({ line }) => ({ line, activity: '' }))]
}

function csvNamesReply(body) {
  const user = body?.messages?.find((m) => m.role === 'user')?.content ?? ''
  const lines = String(user).split('\n')
  const out = []
  for (const line of lines) {
    const match = line.match(/^(\d+),(debit|credit),(.*)$/)
    if (!match) continue
    const [, ref, , rawDescription] = match
    const description = rawDescription.toUpperCase()
    let name = rawDescription.replace(/^"(.*)"$/, '$1').replace(/""/g, '"') || 'Imported transaction'
    if (description.includes('TRANSFER TO SAVINGS')) name = 'Savings transfer'
    else if (description.includes('NORTHWIND PAYROLL') || description.includes('PAYROLL')) name = 'Payroll from Northwind'
    else if (description.includes('INTEREST PAID')) name = 'Interest paid'
    else if (description.includes('HARBOR MARKET')) name = 'Harbor Market'
    else if (description.includes('FABRIKAM')) name = description.includes('HOUSING') ? 'Fabrikam rent payment' : 'Fabrikam card payment'
    out.push(`${ref},${name}`)
  }
  return {
    choices: [{
      finish_reason: 'stop',
      message: { role: 'assistant', content: out.join('\n') },
    }],
  }
}

function categorizeReply(body) {
  const user = body?.messages?.find((m) => m.role === 'user')?.content ?? ''
  const lines = String(user).split('\n')
  let inTransactions = false
  const out = []
  for (const line of lines) {
    if (line === 'TRANSACTIONS') {
      inTransactions = true
      continue
    }
    if (!inTransactions) continue
    const match = line.match(/^(\d+),/)
    if (match) out.push(`${match[1]},,0,,,Not needed`)
  }
  return {
    choices: [{
      finish_reason: 'stop',
      message: { role: 'assistant', content: out.join('\n') },
    }],
  }
}

const server = http.createServer((req, res) => {
  const url = new URL(req.url, `http://${req.headers.host ?? 'localhost'}`)
  if (req.method === 'GET' && url.pathname === '/health') {
    sendJSON(res, 200, { ok: true })
    return
  }
  if (req.method === 'GET' && url.pathname === '/control/stats') {
    sendJSON(res, 200, { count: requests.length, requests })
    return
  }
  if (req.method === 'POST' && url.pathname === '/control/reset') {
    requests = []
    delayMs = 0
    statement = null
    statements = []
    long = null
    repeats = []
    csvMapping = null
    csvActivities = null
    csvAssets = null
    csvSame = null
    sendJSON(res, 200, { ok: true })
    return
  }
  if (req.method === 'POST' && url.pathname === '/control/config') {
    const chunks = []
    req.on('data', (chunk) => chunks.push(chunk))
    req.on('end', () => {
      try {
        const parsed = JSON.parse(Buffer.concat(chunks).toString('utf8') || '{}')
        if (Number.isFinite(parsed.delay_ms) && parsed.delay_ms >= 0) delayMs = parsed.delay_ms
        if (parsed.statement) statement = parsed.statement
        if (Array.isArray(parsed.statements)) statements = parsed.statements
        if (parsed.long) long = parsed.long
        if (parsed.repeats) repeats = parsed.repeats
        if (parsed.csv_mapping) csvMapping = parsed.csv_mapping
        if (parsed.csv_activities) csvActivities = parsed.csv_activities
        if (parsed.csv_assets) csvAssets = parsed.csv_assets
        if (parsed.csv_same) csvSame = parsed.csv_same
        sendJSON(res, 200, { ok: true, delay_ms: delayMs })
      } catch {
        sendJSON(res, 400, { error: 'invalid json' })
      }
    })
    return
  }
  if (req.method === 'POST' && url.pathname === '/v1/chat/completions') {
    const chunks = []
    req.on('data', (chunk) => chunks.push(chunk))
    req.on('end', () => {
      let body = {}
      try { body = JSON.parse(Buffer.concat(chunks).toString('utf8')) } catch { /* recorded as empty */ }
      const content = body?.messages?.[1]?.content
      let pages = 1
      if (Array.isArray(content)) {
        for (const part of content) {
          if (part?.type !== 'text' || typeof part.text !== 'string') continue
          for (const match of part.text.matchAll(/Page (\d+) image\./g)) pages = Math.max(pages, Number(match[1]))
        }
      }
      const system = body?.messages?.[0]?.content ?? ''
      const isNames = typeof system === 'string' && system.includes('short, readable names for a household')
      const isCategorize = typeof system === 'string' && system.includes("You sort a household's bank")
      const isCsvMapping = typeof system === 'string' && system.includes('You name the columns of a CSV')
      const isCsvFile = typeof system === 'string' && system.includes('You read the lines of a personal finance CSV')
      requests.push({
        path: url.pathname,
        model: body?.model ?? '',
        effort: body?.reasoning_effort ?? '',
        pages,
        kind: isNames ? 'csv_names' : isCategorize ? 'categorize' : isCsvMapping ? 'csv_mapping' : isCsvFile ? 'csv_file' : 'statement',
        has_pdf_file: Array.isArray(content) && content.some((part) => part?.type === 'file'),
        has_image: Array.isArray(content) && content.some((part) => part?.type === 'image_url'),
        content_chars: typeof content === 'string' ? content.length : JSON.stringify(content ?? '').length,
      })
      const csvReply = (inner) => ({ choices: [{ finish_reason: 'stop', message: { role: 'assistant', content: JSON.stringify(inner) } }] })
      const reply = () => {
        if (res.writableEnded || res.destroyed) return
        if (isCsvMapping) return sendJSON(res, 200, csvReply(csvMapping ?? {}))
        if (isCsvFile) return sendJSON(res, 200, csvReply({ activities: csvLineAnswers(content), assets: csvAssets ?? [], same_security: csvSame ?? [] }))
        sendJSON(res, 200, isNames ? csvNamesReply(body) : isCategorize ? categorizeReply(body) : extractionReply(body))
      }
      if (delayMs > 0) setTimeout(reply, delayMs)
      else reply()
    })
    return
  }
  sendJSON(res, 404, { error: 'not found' })
})

server.listen(port, '0.0.0.0', () => {
  console.log(`ai-mock listening on ${port}`)
})
