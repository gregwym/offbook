import { expect, it } from 'vitest'
import { render } from '@testing-library/react'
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
