import pg from 'pg'
import { qaDatabaseURL } from './env.mjs'
import { call, deleteThrowawayUsers, withQAClient } from './state.mjs'

const mockURL = process.env.QA_AI_MOCK_URL ?? 'http://localhost:18001'

async function control(path, body) {
  const res = await fetch(`${mockURL}/control/${path}`, body && {
    method: 'POST', headers: { 'content-type': 'application/json' }, body: JSON.stringify(body),
  })
  if (!res.ok) throw new Error(`mock ${path}: HTTP ${res.status}`)
  return res.json()
}

const clearTargets = () => withQAClient(async (client) => {
  await client.query('DELETE FROM ai_use_cases')
  await client.query('DELETE FROM ai_connections')
})

// withStatementAI connects the synthetic AI for statements while run works. The
// AI settings belong to the whole install, so one test uses them at a time.
export async function withStatementAI(suite, cookie, run) {
  const lock = new pg.Client({ connectionString: qaDatabaseURL() })
  await lock.connect()
  await lock.query('SELECT pg_advisory_lock(960960)')
  try {
    await control('reset', {})
    await clearTargets()
    const connection = await call(cookie, 'POST', '/ai/connections', {
      name: 'QA Synthetic Mock', protocol: 'openai', endpoint: 'http://ai-mock:8099/v1', api_key: 'qa-synthetic-key',
    })
    await call(cookie, 'PUT', '/ai/use-cases/statement_extraction', { connection_id: connection.data.id, model: 'gpt-6-luna' })
    await run({
      answer: (body) => control('config', body),
      asked: async () => (await control('stats')).requests.map((r) => r.kind),
    })
  } finally {
    await clearTargets().catch(() => undefined)
    await control('reset', {}).catch(() => undefined)
    await lock.query('SELECT pg_advisory_unlock(960960)').catch(() => undefined)
    await lock.end().catch(() => undefined)
    await deleteThrowawayUsers(suite).catch(() => undefined)
  }
}

// withoutAI keeps the AI of other tests off while the tests of this file run. A
// preview with an open question would otherwise ask their AI first.
export function withoutAI(test) {
  let lock
  test.beforeEach(async () => {
    test.setTimeout(180_000)
    lock = new pg.Client({ connectionString: qaDatabaseURL() })
    await lock.connect()
    await lock.query('SELECT pg_advisory_lock_shared(960960)')
  })
  test.afterEach(() => lock.end())
}
