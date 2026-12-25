import { useEffect, useState } from 'react'
import { Link, Navigate, useLocation, useNavigate } from 'react-router-dom'
import { acceptInvite } from '../api/households'
import { AuthShell } from '../components/AuthShell'
import { Field } from '../components/Field'
import { ServerUnreachable } from '../components/ServerUnreachable'
import { describeError } from '../lib/errors'
import { useAuthStore } from '../store/authStore'
import { useScopeStore } from '../store/scopeStore'

const PROBLEMS: Record<string, string> = {
  INVITE_EXPIRED: 'This invite has expired. Ask whoever sent it for a new one.',
  INVITE_ACCEPTED: 'This invite has already been used. Ask whoever sent it for a new one.',
  INVITE_NOT_FOUND: 'This invite doesn’t work. Open the link from the message again, or ask for a new one.',
  ALREADY_MEMBER: 'You’re already in a household. Leave it first, then open this link again.',
  EMAIL_TAKEN: 'This email already has an account. Sign in to accept the invite.',
}

// InvitePage is where an invite link leads. The token comes after the #, which
// browsers never send to a server, and moves out of the address into the
// history entry, so that a reload keeps it. Only signing up or Accept invite
// uses the invite; opening the link or signing in does not.
export function InvitePage() {
  const { setup, hydrated, unreachable, user, signin, signout, signupWithInvite } = useAuthStore()
  const { hash, state } = useLocation()
  const navigate = useNavigate()
  const token = hash.slice(1) || (state as { invite?: string } | null)?.invite
  const [email, setEmail] = useState('')
  const [password, setPassword] = useState('')
  const [hasAccount, setHasAccount] = useState(false)
  const [busy, setBusy] = useState<'signup' | 'signin' | 'accept' | null>(null)
  const [error, setError] = useState<string | null>(null)

  useEffect(() => {
    if (hash) navigate('/invite', { replace: true, state: { invite: hash.slice(1) } })
  }, [hash, navigate])

  if (!hydrated) return <div className="flex h-dvh items-center justify-center text-soft">Loading…</div>
  if (unreachable) return <ServerUnreachable />
  if (setup && !setup.bootstrapped) return <Navigate to="/setup/admin" replace />
  if (!token) {
    return (
      <AuthShell title="Open your invite link again" sub="This page needs the whole link. Open it from the message you were sent, or ask for a new one.">
        <Link to="/insights" className="btn btn-primary w-full">Go to Offbook</Link>
      </AuthShell>
    )
  }

  const run = async (step: 'signup' | 'signin' | 'accept', action: () => Promise<unknown>) => {
    setError(null)
    setBusy(step)
    try {
      await action()
      if (step !== 'signin') {
        await useScopeStore.getState().hydrate()
        navigate('/h/insights', { replace: true })
      }
    } catch (err) {
      const { code, message } = describeError(err)
      if (code === 'EMAIL_TAKEN') switchTo(true)
      setError((code && PROBLEMS[code]) || message)
    } finally {
      setBusy(null)
    }
  }
  const switchTo = (account: boolean) => {
    setHasAccount(account)
    setPassword('')
    setError(null)
  }

  // A new member is signed in a moment before the household opens.
  if (user && busy !== 'signup') {
    return (
      <AuthShell
        title="Join the household"
        sub={<>You’re signed in as <span className="font-medium text-ink">{user.email ?? `User #${user.id}`}</span>. Your accounts stay private until you share them.</>}
        error={error}
        onSubmit={() => run('accept', () => acceptInvite(token))}
        footer={<>Not you? <button type="button" className="link" onClick={() => { switchTo(true); void signout() }}>Use another account</button></>}
      >
        <button type="submit" disabled={busy !== null} className="btn btn-primary w-full">{busy === 'accept' ? 'Joining…' : 'Accept invite'}</button>
      </AuthShell>
    )
  }

  return (
    <AuthShell
      title={hasAccount ? 'Sign in to accept your invite' : 'Join the household'}
      sub={hasAccount ? undefined : 'Create your Offbook account. Your accounts stay private until you share them.'}
      error={error}
      onSubmit={() => hasAccount
        ? run('signin', () => signin(email, password))
        : run('signup', () => signupWithInvite(email, password, token))}
      footer={<>
        {hasAccount ? 'New to Offbook?' : 'Already use Offbook?'}{' '}
        <button type="button" className="link" disabled={busy !== null} onClick={() => switchTo(!hasAccount)}>{hasAccount ? 'Create an account' : 'Sign in'}</button>
      </>}
    >
      <Field label="Email">
        <input type="email" autoComplete="username" required value={email} onChange={(e) => setEmail(e.target.value)} autoFocus className="input w-full" />
      </Field>
      <Field label={hasAccount ? 'Password' : 'Password (min 8 characters)'}>
        <input
          type="password"
          autoComplete={hasAccount ? 'current-password' : 'new-password'}
          required
          minLength={hasAccount ? undefined : 8}
          value={password}
          onChange={(e) => setPassword(e.target.value)}
          className="input w-full"
        />
      </Field>
      <button type="submit" disabled={busy !== null || !email || !password} className="btn btn-primary w-full">
        {hasAccount ? (busy ? 'Signing in…' : 'Sign in') : (busy ? 'Joining…' : 'Create account and join')}
      </button>
    </AuthShell>
  )
}
