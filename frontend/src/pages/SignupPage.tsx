import { useState } from 'react'
import { Link, Navigate } from 'react-router-dom'
import { AuthShell } from '../components/AuthShell'
import { Field } from '../components/Field'
import { useAuthStore } from '../store/authStore'

export function SignupPage() {
  const { setup, hydrated, user, signup, error, clearError } = useAuthStore()
  const [email, setEmail] = useState('')
  const [password, setPassword] = useState('')
  const [submitting, setSubmitting] = useState(false)

  if (hydrated && setup && !setup.bootstrapped) {
    return <Navigate to="/setup/admin" replace />
  }
  if (user) {
    return <Navigate to="/insights" replace />
  }
  // There, people sign up from their invite link.
  if (setup?.signup_mode === 'invite_only') {
    return <Navigate to="/signin" replace />
  }

  const submit = async () => {
    clearError()
    setSubmitting(true)
    try {
      await signup(email, password)
    } catch {
      // error surfaces via store.
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <AuthShell
      title="Create your account"
      sub="Each user gets their own private book. Households are joined by invite later."
      error={error}
      onSubmit={submit}
      footer={<>Already have an account? <Link to="/signin" className="link">Sign in</Link></>}
    >
      <Field label="Email">
        <input type="email" autoComplete="username" required value={email} onChange={(e) => setEmail(e.target.value)} autoFocus className="input w-full" />
      </Field>
      <Field label="Password (min 8 characters)">
        <input type="password" autoComplete="new-password" required minLength={8} value={password} onChange={(e) => setPassword(e.target.value)} className="input w-full" />
      </Field>
      <button type="submit" disabled={submitting || !email || !password} className="btn btn-primary w-full">
        {submitting ? 'Creating…' : 'Create account'}
      </button>
    </AuthShell>
  )
}
