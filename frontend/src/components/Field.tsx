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
      <span className="mb-1 block text-xs font-medium text-gray-600">{label}</span>
      {children}
      {error && <span className="mt-1 block text-xs text-red-600">{error}</span>}
    </Wrapper>
  )
  return after ? <div>{field}{after}</div> : field
}
