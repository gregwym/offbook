import type { ReactNode } from 'react'

// Field labels one form control. `plain` is for controls that bring their own
// label, such as a picker button. `after` sits below the control, outside the
// label.
export function Field({ label, error, plain, after, className = 'block', children }: {
  label: string
  error?: string | null
  plain?: boolean
  after?: ReactNode
  className?: string
  children: ReactNode
}) {
  const Wrapper = plain ? 'div' : 'label'
  const field = (
    <Wrapper className={`${className} text-sm`}>
      <span className="mb-1 block field-label">{label}</span>
      {children}
      {error && <span role="alert" className="mt-1 block text-xs text-loss">{error}</span>}
    </Wrapper>
  )
  return after ? <div>{field}{after}</div> : field
}
