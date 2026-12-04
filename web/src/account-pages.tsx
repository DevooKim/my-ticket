import { useEffect, useState, type FormEvent, type ReactNode } from 'react'
import { useNavigate } from '@tanstack/react-router'
import { api, ApiError } from './api'
import { currentAccount, meStore, readMe, type Me } from './account'
import { refreshWorkspaces, rememberWorkspace, selectWorkspace, useWorkspaces } from './workspaces'
import { Button } from './components/ui/button'
import { Mark } from './glyphs'
import { login } from './store/client'
import { store } from './store/hooks'
import { rejectionText } from './store/model'

const linkGone = '링크가 만료되었거나 이미 사용되었습니다.'
const loginHint = '아이디 · 영문 소문자, 숫자, -'

// The screens a person sees before the app: login, choosing a login, joining and resetting a password.
function AccountPanel({ title, children }: { title: string; children: ReactNode }) {
  return <main className="login-layout"><div className="glass-panel login-panel">
    <div className="wordmark"><Mark />my-ticket</div>
    <h1 className="text-xl font-medium">{title}</h1>
    {children}
  </div></main>
}

function field(form: HTMLFormElement, name: string) {
  return String(new FormData(form).get(name) ?? '')
}

function reasonOf(error: unknown) {
  if (error instanceof ApiError && error.status === 404 && error.reason === 'link is invalid or expired') return linkGone
  return error instanceof ApiError && error.reason ? rejectionText(error.reason) : '서버가 거절했습니다'
}

// The first account has no login until it chooses one, so the login field may stay empty (SPEC §13.1).
export function Login({ adding = false }: { adding?: boolean }) {
  const workspaces = useWorkspaces()
  const account = currentAccount()
  const workspace = adding ? undefined : workspaces.find(item => item.id === account)
  const fallback = adding ? account : workspaces.find(item => item.id !== account && !item.expired)?.id
  const [error, setError] = useState<string>()
  const [busy, setBusy] = useState(false)
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    setBusy(true)
    setError(undefined)
    try {
      const result = await login(field(event.currentTarget, 'login').trim(), field(event.currentTarget, 'password'))
      if ('me' in result) {
        selectWorkspace(result.me.id, !adding && result.me.id === account ? location.pathname + location.search : '/')
        return
      }
      setError(result.status === 429 ? rejectionText('too many attempts') : '로그인 실패')
    } catch {
      // Keep the form available if the network is down.
      setError('로그인 실패')
    }
    setBusy(false)
  }
  return <AccountPanel title={adding ? '워크스페이스 추가' : '로그인'}>
    {workspace?.login && <p className="text-muted-foreground">{workspace.login}로 로그인하세요</p>}
    <form className="grid gap-4" onSubmit={submit}>
      <label className="grid gap-2">아이디<input className="field" name="login" defaultValue={workspace?.login ?? ''} autoComplete="username" autoCapitalize="none" spellCheck={false} /></label>
      <label className="grid gap-2">비밀번호<input className="field" name="password" type="password" autoComplete="current-password" required /></label>
      {error && <p role="alert" className="text-destructive">{error}</p>}
      <div className="flex justify-end gap-2">
        {(adding || fallback) && <Button type="button" size="lg" variant="outline" disabled={busy} onClick={() => selectWorkspace(fallback)}>취소</Button>}
        <Button type="submit" size="lg" disabled={busy}>로그인</Button>
      </div>
    </form>
  </AccountPanel>
}

// Shown before anything else to the first account while it has no login. It cannot be skipped.
export function ChooseLogin({ me }: { me: Me }) {
  const [error, setError] = useState<string>()
  const [busy, setBusy] = useState(false)
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    setBusy(true)
    setError(undefined)
    try {
      const next = readMe(await api('POST', '/api/me/login', { login: field(event.currentTarget, 'login').trim(), name: field(event.currentTarget, 'name') }))
      if (next) {
        meStore.set(next)
        await refreshWorkspaces()
      }
    } catch (err) {
      setError(reasonOf(err))
    }
    setBusy(false)
  }
  return <AccountPanel title="아이디 정하기">
    <p className="text-muted-foreground">로그인할 때 쓰는 아이디입니다. 정한 뒤에는 바꿀 수 없습니다.</p>
    <form className="grid gap-4" onSubmit={submit}>
      <label className="grid gap-2">{loginHint}<input className="field font-mono" name="login" autoComplete="username" autoCapitalize="none" spellCheck={false} required pattern="[a-z0-9\-]{2,31}" /></label>
      <label className="grid gap-2">이름<input className="field" name="name" defaultValue={me.name} maxLength={40} required /></label>
      {error && <p role="alert" className="text-destructive">{error}</p>}
      <Button type="submit" size="lg" className="justify-self-end" disabled={busy}>저장</Button>
    </form>
  </AccountPanel>
}

type LinkState<T> = { kind: 'checking' } | { kind: 'gone' } | { kind: 'failed' } | { kind: 'ready'; value: T }

// The secret is after `#`, so it never reaches server logs or a Referer (SPEC §10.2).
function useLink<T>(path: string, read: (data: unknown) => T | undefined): [string, LinkState<T>] {
  const token = location.hash.replace(/^#/, '')
  const [state, setState] = useState<LinkState<T>>({ kind: 'checking' })
  useEffect(() => {
    let current = true
    api('POST', path, { token }).then(data => {
      const value = read(data)
      if (current) setState(value === undefined ? { kind: 'failed' } : { kind: 'ready', value })
    }).catch((err: unknown) => {
      if (current) setState(err instanceof ApiError && err.status === 404 ? { kind: 'gone' } : { kind: 'failed' })
    })
    return () => { current = false }
  }, [path, read, token])
  return [token, state]
}

function text(key: string) {
  return (data: unknown) => {
    const value = typeof data === 'object' && data !== null ? (data as Record<string, unknown>)[key] : undefined
    return typeof value === 'string' ? value : undefined
  }
}
const readInviter = text('inviter')
const readLogin = text('login')

function LinkProblem({ state }: { state: { kind: 'checking' | 'gone' | 'failed' } }) {
  if (state.kind === 'checking') return <p role="status" className="text-muted-foreground">불러오는 중</p>
  return <p role="alert" className="text-destructive">{state.kind === 'gone' ? linkGone : '서버가 거절했습니다'}</p>
}

// /join#<secret>: an invite link makes an account and logs in as it.
export function JoinPage() {
  const [token, state] = useLink('/api/join/check', readInviter)
  const [error, setError] = useState<string>()
  const [busy, setBusy] = useState(false)
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    setBusy(true)
    setError(undefined)
    const form = event.currentTarget
    try {
      const me = readMe(await api('POST', '/api/join', {
        token, login: field(form, 'login').trim(), name: field(form, 'name'), password: field(form, 'password'),
      }))
      if (!me) throw new Error('Invalid account')
      await rememberWorkspace(me)
      selectWorkspace(me.id)
      return
    } catch (err) {
      setError(reasonOf(err))
    }
    setBusy(false)
  }
  return <AccountPanel title="계정 만들기">
    {state.kind !== 'ready' ? <LinkProblem state={state} /> : <>
      <p className="text-muted-foreground">{state.value} 님이 초대했습니다.</p>
      <form className="grid gap-4" onSubmit={submit}>
        <label className="grid gap-2">{loginHint}<input className="field font-mono" name="login" autoComplete="username" autoCapitalize="none" spellCheck={false} required pattern="[a-z0-9\-]{2,31}" /></label>
        <label className="grid gap-2">이름<input className="field" name="name" autoComplete="name" maxLength={40} required /></label>
        <label className="grid gap-2">비밀번호 · 8자 이상<input className="field" name="password" type="password" autoComplete="new-password" minLength={8} required /></label>
        {error && <p role="alert" className="text-destructive">{error}</p>}
        <Button type="submit" size="lg" className="justify-self-end" disabled={busy}>계정 만들기</Button>
      </form>
    </>}
  </AccountPanel>
}

// /reset#<secret>: a reset link sets a new password and ends every session of the account.
export function ResetPage() {
  const [token, state] = useLink('/api/reset/check', readLogin)
  const [error, setError] = useState<string>()
  const [busy, setBusy] = useState(false)
  const navigate = useNavigate()
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    setBusy(true)
    setError(undefined)
    try {
      await api('POST', '/api/reset', { token, password: field(event.currentTarget, 'password') })
      store.notify('비밀번호를 변경했습니다.', true)
      void navigate({ to: '/', replace: true })
      return
    } catch (err) {
      setError(reasonOf(err))
    }
    setBusy(false)
  }
  return <AccountPanel title="비밀번호 재설정">
    {state.kind !== 'ready' ? <LinkProblem state={state} /> : <form className="grid gap-4" onSubmit={submit}>
      <label className="grid gap-2">아이디<input className="field font-mono" name="login" value={state.value} readOnly disabled autoComplete="username" /></label>
      <label className="grid gap-2">새 비밀번호 · 8자 이상<input className="field" name="password" type="password" autoComplete="new-password" minLength={8} required /></label>
      {error && <p role="alert" className="text-destructive">{error}</p>}
      <Button type="submit" size="lg" className="justify-self-end" disabled={busy}>비밀번호 변경</Button>
    </form>}
  </AccountPanel>
}
