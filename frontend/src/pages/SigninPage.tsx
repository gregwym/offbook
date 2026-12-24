import { useState } from 'react'
import { Link, Navigate } from 'react-router-dom'
import { OffbookMark } from '../components/OffbookMark'
import { useAuthStore } from '../store/authStore'
import { AuthShell } from './SetupAdminPage'

export function SigninPage() {
  const { setup, hydrated, user, signin, error, clearError } = useAuthStore()
  const [email, setEmail] = useState('')
  const [password, setPassword] = useState('')
  const [submitting, setSubmitting] = useState(false)

  // Auth-state-driven redirects: not bootstrapped → setup, already signed-in → dashboard.
  if (hydrated && setup && !setup.bootstrapped) {
    return <Navigate to="/setup/admin" replace />
  }
  if (user) {
    return <Navigate to="/insights" replace />
  }

  const submit = async (e: React.FormEvent) => {
    e.preventDefault()
    clearError()
    setSubmitting(true)
    try {
      await signin(email, password)
    } catch {
      // error surfaces via store; nothing to do.
    } finally {
      setSubmitting(false)
    }
  }

  // Both modes have a self-service signup path now — local_multi_tenant
  // takes plain email+password, invite_only takes an invite token too.
  const canSignup = setup?.signup_mode === 'local_multi_tenant' || setup?.signup_mode === 'invite_only'

  return (
    <AuthShell>
      <h1 className="inline-flex items-center gap-2 text-xl font-semibold text-ink">
        <OffbookMark size={32} />
        Sign in to Offbook
      </h1>

      <form onSubmit={submit} className="mt-6 space-y-4">
        <label className="block">
          <div className="text-sm font-medium text-body mb-1">Email</div>
          <input
            type="email"
            required
            value={email}
            onChange={(e) => setEmail(e.target.value)}
            autoFocus
            className="input w-full"
          />
        </label>
        <label className="block">
          <div className="text-sm font-medium text-body mb-1">Password</div>
          <input
            type="password"
            required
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
          disabled={submitting || !email || !password}
          className="btn btn-primary w-full"
        >
          {submitting ? 'Signing in…' : 'Sign in'}
        </button>
      </form>

      <div className="mt-4 text-center text-xs text-sub">
        {canSignup && (
          <>
            {setup?.signup_mode === 'invite_only' ? 'Have an invite?' : "Don't have an account?"}{' '}
            <Link to="/signup" className="link">
              {setup?.signup_mode === 'invite_only' ? 'Accept invite' : 'Sign up'}
            </Link>
          </>
        )}
      </div>
    </AuthShell>
  )
}
