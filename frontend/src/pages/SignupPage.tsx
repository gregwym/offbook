import { useState } from 'react'
import { Link, Navigate } from 'react-router-dom'
import { useAuthStore } from '../store/authStore'
import { AuthShell } from './SetupAdminPage'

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

  const submit = async (e: React.FormEvent) => {
    e.preventDefault()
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
    <AuthShell>
      <h1 className="text-xl font-semibold text-ink">
        {inviteRequired ? 'Accept your invite' : 'Create your account'}
      </h1>
      <p className="mt-1 text-sm text-sub">
        {inviteRequired
          ? 'Enter your invite token along with the credentials you want to use. Accepting an invite joins you to the household automatically.'
          : 'Each user gets their own private book. Households are joined by invite later.'}
      </p>

      <form onSubmit={submit} className="mt-6 space-y-4">
        {inviteRequired && (
          <label className="block">
            <div className="text-sm font-medium text-body mb-1">Invite token</div>
            <input
              type="text"
              required
              value={inviteToken}
              onChange={(e) => setInviteToken(e.target.value)}
              placeholder="Paste the token your admin shared"
              autoFocus
              className="input input-sm w-full font-mono"
            />
            <div className="mt-1 text-[11px] text-sub">
              Tokens expire after 7 days. If yours doesn't work, ask the household owner to mint a
              new one.
            </div>
          </label>
        )}
        <label className="block">
          <div className="text-sm font-medium text-body mb-1">Email</div>
          <input
            type="email"
            required
            value={email}
            onChange={(e) => setEmail(e.target.value)}
            autoFocus={!inviteRequired}
            className="input w-full"
          />
        </label>
        <label className="block">
          <div className="text-sm font-medium text-body mb-1">Password (min 8 characters)</div>
          <input
            type="password"
            required
            minLength={8}
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            className="input w-full"
          />
        </label>

        {error && (
          <div className="note note-error">
            {error}
          </div>
        )}

        <button
          type="submit"
          disabled={submitting || !email || !password || (inviteRequired && !inviteToken.trim())}
          className="btn btn-primary w-full"
        >
          {submitting
            ? inviteRequired
              ? 'Accepting invite…'
              : 'Creating account…'
            : inviteRequired
              ? 'Accept invite & create account →'
              : 'Create account →'}
        </button>
      </form>

      <div className="mt-4 text-center text-xs text-sub">
        Already have an account?{' '}
        <Link to="/signin" className="link">Sign in</Link>
      </div>
    </AuthShell>
  )
}
