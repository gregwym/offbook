import { fireEvent, screen } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { expect, it, vi } from 'vitest'
import { server } from '../../test/server'
import { renderPage } from '../../test/testUtils'
import { RuleCreatedToast } from './RuleCreatedToast'

it('says when the new rule could not be applied and offers it again', async () => {
  server.use(http.post('/api/v1/categorization-rules/apply', () => HttpResponse.json({ error: 'internal error' }, { status: 500 })))
  const onApplied = vi.fn()
  renderPage(<RuleCreatedToast pattern="CORNER" onApplied={onApplied} onDismiss={() => {}} />)
  fireEvent.click(screen.getByRole('button', { name: 'Apply to existing transactions' }))
  expect(await screen.findByText(/applying it failed/)).toBeVisible()
  expect(screen.getByRole('button', { name: 'Apply to existing transactions' })).toBeEnabled()
  expect(onApplied).not.toHaveBeenCalled()
})
