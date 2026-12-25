import { useState } from 'react'
import { Link, Navigate } from 'react-router-dom'
import { AuthShell } from '../components/AuthShell'
import { Field } from '../components/Field'
import { useAuthStore } from '../store/authStore'

export function SignupPage() {
  const { setup, hydrated, user, signup, signupWithInvite, error, clearError } = useAuthStore()
  const [email, setEmail] = useState('')
  const [password, setPassword] = useState('')
  const [inviteToken, setInviteToken] = useState('')
  const [submitting, setSubmitting] = useState(false)

  if (hydrated && setup && !setup.bootstrapped) {
    return <Navigate to="/setup/admin" replace />
  }
  if (user) {
    return <Navigate to="/insights" replace />
  }

  // Invite-only mode requires a token; local-multi-tenant mode doesn't.
  const inviteRequired = setup?.signup_mode === 'invite_only'

  const submit = async () => {
    clearError()
    setSubmitting(true)
    try {
      if (inviteRequired) {
        await signupWithInvite(email, password, inviteToken)
      } else {
        await signup(email, password)
      }
    } catch {
      // error surfaces via store.
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <AuthShell
      title={inviteRequired ? 'Accept your invite' : 'Create your account'}
      sub={inviteRequired
        ? 'Accepting an invite joins you to the household automatically.'
        : 'Each user gets their own private book. Households are joined by invite later.'}
      error={error}
      onSubmit={submit}
      footer={<>Already have an account? <Link to="/signin" className="link">Sign in</Link></>}
    >
      {inviteRequired && (
        <Field
          label="Invite token"
          after={<p className="mt-1 text-xs text-sub">Tokens expire after 7 days. If yours doesn’t work, ask the household owner for a new one.</p>}
        >
          <input
            type="text"
            autoComplete="off"
            required
            value={inviteToken}
            onChange={(e) => setInviteToken(e.target.value)}
            placeholder="Paste the token you were sent"
            autoFocus
            className="input w-full font-mono"
          />
        </Field>
      )}
      <Field label="Email">
        <input type="email" autoComplete="username" required value={email} onChange={(e) => setEmail(e.target.value)} autoFocus={!inviteRequired} className="input w-full" />
      </Field>
      <Field label="Password (min 8 characters)">
        <input type="password" autoComplete="new-password" required minLength={8} value={password} onChange={(e) => setPassword(e.target.value)} className="input w-full" />
      </Field>
      <button
        type="submit"
        disabled={submitting || !email || !password || (inviteRequired && !inviteToken.trim())}
        className="btn btn-primary w-full"
      >
        {submitting ? 'Creating…' : inviteRequired ? 'Accept invite and create account' : 'Create account'}
      </button>
    </AuthShell>
  )
}
