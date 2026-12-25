import { useState } from 'react'
import { Navigate } from 'react-router-dom'
import { AuthShell } from '../components/AuthShell'
import { Field } from '../components/Field'
import { useAuthStore } from '../store/authStore'
import type { SignupMode } from '../types/auth'

export function SetupAdminPage() {
  const { setup, hydrated, user, setupAdmin, error, clearError } = useAuthStore()
  const [email, setEmail] = useState('')
  const [password, setPassword] = useState('')
  const [mode, setMode] = useState<SignupMode>('invite_only')
  const [submitting, setSubmitting] = useState(false)

  // Once setup-status reports bootstrapped, this page is no longer reachable.
  if (hydrated && setup?.bootstrapped) {
    return <Navigate to={user ? '/insights' : '/signin'} replace />
  }

  const submit = async () => {
    clearError()
    setSubmitting(true)
    try {
      await setupAdmin(email, password, mode)
      // hydrate-fired Navigate above will move us to /insights.
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <AuthShell title="Set up your admin account" error={error} onSubmit={submit}>
      <Field label="Admin email">
        <input type="email" autoComplete="username" required value={email} onChange={(e) => setEmail(e.target.value)} className="input w-full" autoFocus />
      </Field>
      <Field label="Password (min 8 characters)">
        <input type="password" autoComplete="new-password" required minLength={8} value={password} onChange={(e) => setPassword(e.target.value)} className="input w-full" />
      </Field>
      <fieldset className="space-y-2">
        <legend className="mb-1 field-label">Who can sign up</legend>
        <ModeOption
          checked={mode === 'invite_only'}
          onChange={() => setMode('invite_only')}
          label="Only people you invite"
          description="Recommended. Others sign up with an invite from you."
        />
        <ModeOption
          checked={mode === 'local_multi_tenant'}
          onChange={() => setMode('local_multi_tenant')}
          label="Anyone who can open this site"
          description="Use it only on a network you trust."
        />
      </fieldset>
      <button type="submit" disabled={submitting || !email || !password} className="btn btn-primary w-full">
        {submitting ? 'Creating…' : 'Create admin account'}
      </button>
    </AuthShell>
  )
}

function ModeOption({
  checked,
  onChange,
  label,
  description,
}: {
  checked: boolean
  onChange: () => void
  label: string
  description: string
}) {
  return (
    <label
      className={`flex items-start gap-2.5 rounded-lg border p-3 ${checked ? 'border-accent bg-tint' : 'border-line hover:bg-muted'}`}
    >
      <input type="radio" name="signup-mode" checked={checked} onChange={onChange} className="mt-0.5" />
      <div>
        <div className="font-medium text-ink">{label}</div>
        <div className="text-xs text-sub">{description}</div>
      </div>
    </label>
  )
}
