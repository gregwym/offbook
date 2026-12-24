import { useState } from 'react'
import { Link, Navigate } from 'react-router-dom'
import { AuthShell } from '../components/AuthShell'
import { Field } from '../components/Field'
import { useAuthStore } from '../store/authStore'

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

  const submit = async () => {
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

  const invited = setup?.signup_mode === 'invite_only'

  return (
    <AuthShell
      title="Sign in to Offbook"
      error={error}
      onSubmit={submit}
      // Both modes have a sign-up page; an invite-only instance also asks for
      // the invite there.
      footer={setup?.signup_mode && (
        <>{invited ? 'Have an invite?' : "Don't have an account?"} <Link to="/signup" className="link">{invited ? 'Accept invite' : 'Sign up'}</Link></>
      )}
    >
      <Field label="Email">
        <input type="email" autoComplete="username" required value={email} onChange={(e) => setEmail(e.target.value)} autoFocus className="input w-full" />
      </Field>
      <Field label="Password">
        <input type="password" autoComplete="current-password" required value={password} onChange={(e) => setPassword(e.target.value)} className="input w-full" />
      </Field>
      <button type="submit" disabled={submitting || !email || !password} className="btn btn-primary w-full">
        {submitting ? 'Signing in…' : 'Sign in'}
      </button>
    </AuthShell>
  )
}
