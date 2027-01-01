import { expect, it } from 'vitest'
import { http, HttpResponse } from 'msw'
import { server } from '../test/server'
import { useAuthStore } from './authStore'
import { useRulesStore } from './rulesStore'

const user = (id: number) => ({ id, email: `user${id}@example.com`, is_admin: false })

it('leaves the next user none of the last one’s rules, nor a list still on its way', async () => {
  let open = () => {}
  let wait = Promise.resolve()
  server.use(http.get('/api/v1/categorization-rules', async () => {
    await wait
    return HttpResponse.json({ data: [{ id: 5, pattern: 'first user only' }], total: 1 })
  }))
  useAuthStore.setState({ user: user(1) })
  await useRulesStore.getState().fetch()
  expect(useRulesStore.getState().rules).toHaveLength(1)

  wait = new Promise((resolve) => { open = resolve })
  const late = useRulesStore.getState().fetch()
  useAuthStore.setState({ user: user(2) })
  expect(useRulesStore.getState()).toMatchObject({ rules: [], loaded: false })
  open()
  await late
  expect(useRulesStore.getState()).toMatchObject({ rules: [], loaded: false })
})
