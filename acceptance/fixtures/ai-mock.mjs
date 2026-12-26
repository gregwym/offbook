#!/usr/bin/env node
// Isolated synthetic AI receiver for QA journeys. It never talks to a real
// provider and only serves deterministic OpenAI-compatible extraction replies.
import http from 'node:http'

const port = Number(process.env.PORT ?? 8099)
let delayMs = 0
// What the next statements read as, instead of the default one.
let statement = null
let requests = []

function sendJSON(res, status, body) {
  const raw = JSON.stringify(body)
  res.writeHead(status, { 'content-type': 'application/json', 'content-length': Buffer.byteLength(raw) })
  res.end(raw)
}

function extractionReply(body) {
  const content = body?.messages?.[1]?.content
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
  const inner = statement ?? {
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
      requests.push({
        path: url.pathname,
        model: body?.model ?? '',
        effort: body?.reasoning_effort ?? '',
        pages,
        kind: isNames ? 'csv_names' : isCategorize ? 'categorize' : 'statement',
        has_pdf_file: Array.isArray(content) && content.some((part) => part?.type === 'file'),
        has_image: Array.isArray(content) && content.some((part) => part?.type === 'image_url'),
        content_chars: typeof content === 'string' ? content.length : JSON.stringify(content ?? '').length,
      })
      const reply = () => {
        if (res.writableEnded || res.destroyed) return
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
