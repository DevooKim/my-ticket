import { useState, type FormEvent } from 'react'
import { Layers2, X } from 'lucide-react'
import { Button } from './components/ui/button'
import { login } from './store/client'
import { store, useStore } from './store/hooks'

export function Login() {
  const [error, setError] = useState(false)
  const [busy, setBusy] = useState(false)
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    setBusy(true)
    setError(false)
    try {
      if (await login(String(new FormData(event.currentTarget).get('password')))) {
        location.reload()
        return
      }
    } catch {
      // Keep the form available if the network is down.
    }
    setBusy(false)
    setError(true)
  }
  return <main className="login-layout"><div className="glass-panel login-panel">
    <div className="wordmark"><Layers2 />my-ticket</div>
    <h1 className="text-xl font-medium">로그인</h1>
    <form className="grid gap-4" onSubmit={submit}>
      <label className="grid gap-2">비밀번호<input className="field" name="password" type="password" autoComplete="current-password" required /></label>
      {error && <p role="alert" className="text-destructive">로그인 실패</p>}
      <Button type="submit" size="lg" className="justify-self-end" disabled={busy}>로그인</Button>
    </form>
  </div></main>
}

export function ConnectionStatus() {
  const { online, pending } = useStore()
  return (
    <p role="status" className="connection-status flex flex-wrap gap-x-2 text-[13px]/4 text-muted-foreground">
      <span>{online ? '온라인' : '다시 연결 중'}</span>
      {pending > 0 && <span>동기화 대기 {pending}개</span>}
    </p>
  )
}

export function MutationToast() {
  const { toast } = useStore()
  if (!toast) return null
  return (
    <div className="mutation-toast fixed inset-x-4 bottom-24 z-[60] ml-auto flex items-start gap-2 rounded-xl border border-border bg-popover p-4 text-sm md:bottom-4 md:left-auto md:max-w-md">
      <p role="alert" className="whitespace-pre-line text-destructive">실패: {toast}</p>
      <Button variant="ghost" size="icon" aria-label="닫기" onClick={store.dismissToast}><X aria-hidden strokeWidth={1.5} /></Button>
    </div>
  )
}
