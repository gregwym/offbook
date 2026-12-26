import { useState } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, expect, it, vi } from 'vitest'
import { render, screen } from '@testing-library/react'
import { ModalShell } from './ModalShell'

const sheet = (title: string) => <ModalShell key={title} title={title} onClose={() => {}}>{title}</ModalShell>

it('lets the page scroll again when the sheets close in any order', () => {
  const { rerender } = render(<>{sheet('Detail')}{sheet('Question')}</>)
  expect(document.body.style.overflow).toBe('hidden')
  rerender(<>{sheet('Question')}</>)
  expect(document.body.style.overflow).toBe('hidden')
  rerender(<></>)
  expect(document.body.style.overflow).toBe('')
})

// React's own timing: act() would run every effect before the key is pressed.
const env = globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }
const before = env.IS_REACT_ACT_ENVIRONMENT
afterEach(() => { env.IS_REACT_ACT_ENVIRONMENT = before })

it('closes on Escape as soon as it shows that it can be closed', async () => {
  env.IS_REACT_ACT_ENVIRONMENT = false
  const onClose = vi.fn()
  let saved = () => {}
  function Sheet() {
    const [saving, setSaving] = useState(true)
    saved = () => setSaving(false)
    return <ModalShell title="Sheet" onClose={onClose} closeDisabled={saving}>Body</ModalShell>
  }
  const box = document.body.appendChild(document.createElement('div'))
  const root = createRoot(box)
  root.render(<Sheet />)
  const close = await screen.findByRole('button', { name: 'Close' })
  expect(close).toBeDisabled()
  await new Promise((done) => setTimeout(done, 20))

  const shown = new Promise<void>((done) => new MutationObserver(() => {
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    done()
  }).observe(close, { attributes: true, attributeFilter: ['disabled'] }))
  setTimeout(saved)
  await shown
  expect(onClose).toHaveBeenCalledTimes(1)
  root.unmount()
  box.remove()
})
