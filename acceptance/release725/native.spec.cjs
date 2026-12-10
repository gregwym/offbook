const { expect, test } = require('@playwright/test')
const { execFileSync } = require('node:child_process')
const { randomBytes, randomUUID } = require('node:crypto')
const samples = require('./samples.json')

const revision = 'ef4c7399ba60ab886ae9699e6c5d0759fe452410'
const images = {
  backend: 'ghcr.io/gregwym/offbook-backend@sha256:0a0db9c2e2d9c616d542aad2516fcd0c113eeea4902ed5fc125f7258f296a318',
  frontend: 'ghcr.io/gregwym/offbook-frontend@sha256:455810b7e899458b68716dceda6677e5729a171b8d9284c5ad44bd1c6092376f',
}
function cmd(binary, args, env = {}) {
  return execFileSync(binary, args, {encoding: 'utf8', env: {...process.env, ...env}, timeout: 120000}).trim()
}
function docker(...args) { return cmd('docker', args) }
function snapshot(name) {
  return JSON.parse(docker('inspect', '--format', '{"id":"{{.Id}}","image":"{{.Image}}","started":"{{.State.StartedAt}}","pid":{{.State.Pid}},"running":{{.State.Running}},"restarts":{{.RestartCount}},"exit":{{.State.ExitCode}},"oom":{{.State.OOMKilled}}}', name))
}
function fundingRows(db, id) {
  expect(Number.isSafeInteger(id) && id > 0).toBe(true)
  const values = docker('exec', db, 'psql', '-v', 'ON_ERROR_STOP=1', '-At', '-U', 'postgres', '-d','sample', '-c',
    "SELECT amount FROM transactions WHERE source='csv' AND deleted_at IS NULL AND account_id="+id+" ORDER BY transaction_date,id")
  return values ? values.split('\n').map(Number) : []
}
async function health(url) {
  const response = await fetch(url+'/api/v1/health', {signal: AbortSignal.timeout(5000)})
  expect(response.status).toBe(200)
  expect((await response.json()).data).toEqual({status:'ok',version:revision})
}
async function clickImport(page, button, status) {
  const match = page.waitForResponse(r => new URL(r.url()).pathname.endsWith('/transactions/import') && r.request().method() === 'POST')
  await button.click()
  const response = await match
  expect(response.status()).toBe(status)
  return response.json()
}
async function preview(page, s) {
  await page.getByRole('button', {name:'Import transactions into '+s.name,exact:true}).click()
  const dialog = page.getByRole('dialog',{name:'Import transactions'})
  await expect(dialog.locator('select').first().locator('option:checked')).toHaveText(s.name)
  await dialog.locator('input[type=file]').setInputFiles({name:'sample.csv',mimeType:'text/csv',buffer:Buffer.from(s.csv)})
  const button = dialog.getByRole('button',{name:'Preview',exact:true})
  if (s.headers) {
    const unmapped = await clickImport(page, button, 400)
    expect(unmapped.code).toBe('IMPORT_UNMAPPABLE')
    expect(unmapped.headers).toEqual(s.headers)
    let labels = [/^Date\b/, /^Description\b/, /^Amount\b/]
    if (s.headers.length === 4) {
      await dialog.getByLabel('Separate debit & credit columns').check()
      labels = [/^Date\b/, /^Description\b/, /^Money out/, /^Money in/]
    }
    for (const [i, label] of labels.entries()) await dialog.getByRole('combobox',{name:label}).selectOption(s.headers[i])
  }
  const result = await clickImport(page, button, 200)
  return {dialog, data:result.data}
}
function checkRows(data, sample, status) {
  expect(data.rows.filter(r => r.status === status).map(r => [r.line, Number(r.amount)])).toEqual(sample.rows)
  expect(data.rows.filter(r => r.status === 'error' && r.error).map(r => r.line)).toEqual(sample.errorLine ? [sample.errorLine] : [])
  expect(data.total_rows).toBe(sample.rows.length+Number(!!sample.errorLine))
  expect(data.error_count).toBe(Number(!!sample.errorLine))
}
async function fixture(page, origin, db, s) {
  await page.goto(origin+'/accounts/add')
  await page.getByRole('button',{name:'Add manually',exact:true}).click()
  await page.getByLabel('Account name').fill(s.name)
  await page.getByLabel('Institution').fill('manual')
  const created = page.waitForResponse(r => new URL(r.url()).pathname === '/api/v1/accounts' && r.request().method() === 'POST')
  await page.getByRole('button',{name:'Create account',exact:true}).click()
  const accountResponse = await created
  expect(accountResponse.status()).toBe(201)
  const {data:{id}} = await accountResponse.json()
  const count = s.rows.length
  const amounts = s.rows.map(row => row[1])
  const first = await preview(page,s)
  checkRows(first.data,s,'new')
  expect(first.data.inserted_count).toBe(0)
  expect(fundingRows(db,id)).toEqual([])
  await expect(first.dialog.getByText(count+' new',{exact:true})).toBeVisible()
  if (s.errorLine) await expect(first.dialog.getByText('1 skipped',{exact:true})).toBeVisible()
  const committed = await clickImport(page,first.dialog.getByRole('button',{name:'Import '+count+' new'}),200)
  checkRows(committed.data,s,'new')
  expect(committed.data.inserted_count).toBe(count)
  expect(fundingRows(db,id)).toEqual(amounts)
  await expect(first.dialog).toBeHidden()
  const replay = await preview(page,s)
  checkRows(replay.data,s,'duplicate')
  expect(replay.data.inserted_count).toBe(0)
  await expect(replay.dialog.getByText(count+' duplicate',{exact:true})).toBeVisible()
  await expect(replay.dialog.getByRole('button',{name:'Import 0 new'})).toBeDisabled()
  expect(fundingRows(db,id)).toEqual(amounts)
  await replay.dialog.getByRole('button',{name:'Cancel'}).click()
  console.log('CSV OK', JSON.stringify({sample:s.name,rows:s.rows,errorLine:s.errorLine,replayAdded:0}))
}
test.use({trace:'off',video:'off',screenshot:'off'})
test('published images on native amd64, two independent fresh ledgers', async ({page}, info) => {
  test.setTimeout(480000)
  const kernel = cmd('uname',['-sm'])
  const engine = docker('info','--format','{{.OSType}}/{{.Architecture}}')
  const cpu = cmd('lscpu',[]).split('\n').filter(s => /^(Architecture|Model name|Hypervisor vendor):/.test(s))
  console.log('NATIVE',JSON.stringify({kernel,engine,cpu,arch:process.env.RUNNER_ARCH,os:process.env.RUNNER_OS,provider:process.env.RUNNER_ENVIRONMENT,project:info.project.name}))
  expect(kernel).toBe('Linux x86_64')
  expect(process.env.RUNNER_ARCH).toBe('X64')
  expect(process.env.RUNNER_OS).toBe('Linux')
  expect(engine).toBe('linux/x86_64')
  const ids = {}
  for (const [role, ref] of Object.entries(images)) {
    docker('pull','--platform','linux/amd64',ref)
    const image = JSON.parse(docker('image','inspect',ref))[0]
    expect([image.Os,image.Architecture]).toEqual(['linux','amd64'])
    expect(image.RepoDigests).toContain(ref)
    expect(image.Config.Labels['org.opencontainers.image.revision']).toBe(revision)
    expect(image.Config.Labels['org.opencontainers.image.source']).toBe('https://github.com/gregwym/offbook')
    ids[role]=image.Id
    console.log('IMAGE',role,ref,image.Id)
  }
  for (const round of [1,2]) {
    const network = 'release725-'+randomUUID()
    const containers = []
    function start(role, args, env={}) {
      const name = network+'-'+role
      cmd('docker',['run','-d','--name',name,'--network',network,'--network-alias',role,...Object.keys(env).flatMap(k=>['-e',k]),...args],env)
      containers.push(name)
      return name
    }
    docker('network','create',network)
    try {
      const pgPass=randomBytes(24).toString('hex')
      const db=start('postgres',['--tmpfs','/var/lib/postgresql/data','postgres:16-alpine'],{POSTGRES_PASSWORD:pgPass,POSTGRES_DB:'sample'})
      await expect.poll(() => {
        try {return docker('exec',db,'pg_isready','-h','127.0.0.1','-U','postgres','-d','sample').includes('accepting connections')} catch { return false }
      },{timeout:60000}).toBe(true)
      const api=start('backend',[images.backend],{APP_ENV:'prod',DATABASE_URL:'postgres://postgres:'+pgPass+'@postgres:5432/sample?sslmode=disable',SESSION_SECRET:randomBytes(40).toString('hex'),FRONTEND_URL:'https://offbook.example.invalid'})
      const web=start('frontend',['-p','127.0.0.1::80',images.frontend])
      const origin='http://'+docker('port',web,'80/tcp')
      await expect.poll(async () => {try {await health(origin);return true} catch {return false}},{timeout:60000}).toBe(true)
      const before = Object.fromEntries(containers.map(n=>[n,snapshot(n)]))
      expect(before[api].image).toBe(ids.backend)
      expect(before[web].image).toBe(ids.frontend)
      console.log('BEGIN',info.project.name,round,JSON.stringify(before))
      expect((await (await fetch(origin+'/api/v1/setup/status')).json()).data.bootstrapped).toBe(false)
      await page.context().clearCookies()
      await page.goto(origin)
      await page.getByLabel('Admin email').fill('sample@example.invalid')
      await page.getByLabel(/^Password/).fill(randomBytes(24).toString('hex'))
      await page.getByRole('button',{name:/Create admin account/}).click()
      await expect(page).toHaveURL(/\/insights$/)
      for (const sample of samples) {
        await test.step(info.project.name+' fresh ledger '+round+': '+sample.name,async()=>fixture(page,origin,db,sample))
        await health(origin)
      }
      const after = Object.fromEntries(containers.map(n=>[n,snapshot(n)]))
      expect(after).toEqual(before)
      for (const state of Object.values(after)) expect([state.running,state.restarts,state.oom,state.exit]).toEqual([true,0,false,0])
      const sums=docker('exec',db,'psql','-At','-U','postgres','-d','sample','-c',"SELECT count(*),sum(amount)::numeric(18,2) FROM transactions WHERE source='csv' AND deleted_at IS NULL")
      expect(sums).toBe('12|57.70')
      console.log('COMPLETE',info.project.name,round,'csv rows|net USD',sums,'health 200',revision,JSON.stringify(after))
    } catch (e) {
      for (const n of containers) {
        console.log('DIAGNOSTIC', n,JSON.stringify(snapshot(n)))
        if (n.endsWith('-backend')) {
          const logs=execFileSync('docker',['logs',n],{encoding:'utf8',stdio:['ignore','pipe','pipe']})
          console.log(logs.split('\n').filter(l=>/fatal error|unexpected fault|panic:|SIGSEGV|runtime\.|\/transactions\/import/.test(l)).slice(-30).join('\n'))
        }
      }
      throw e
    } finally {
      for (const n of containers.reverse()) docker('rm','-f','-v',n)
      docker('network','rm',network)
    }
  }
})
