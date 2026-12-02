import { useState, useSyncExternalStore, type FormEvent } from 'react'
import { X } from 'lucide-react'
import { Button } from './components/ui/button'
import { Mark } from './glyphs'
import { login } from './store/client'
import { store, useStore } from './store/hooks'
import { reopenWithUpdate, useUpdateReady } from './pwa'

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
    <div className="wordmark"><Mark />my-ticket</div>
    <h1 className="text-xl font-medium">로그인</h1>
    <form className="grid gap-4" onSubmit={submit}>
      <label className="grid gap-2">비밀번호<input className="field" name="password" type="password" autoComplete="current-password" required /></label>
      {error && <p role="alert" className="text-destructive">로그인 실패</p>}
      <Button type="submit" size="lg" className="justify-self-end" disabled={busy}>로그인</Button>
    </form>
  </div></main>
}

function subscribeNetwork(listener: () => void) {
  window.addEventListener('online', listener)
  window.addEventListener('offline', listener)
  return () => {
    window.removeEventListener('online', listener)
    window.removeEventListener('offline', listener)
  }
}

export function connectionLabel(socketOnline: boolean, deviceOnline: boolean) {
  if (socketOnline) return '온라인'
  return deviceOnline ? '다시 연결 중' : '오프라인'
}

export function ConnectionStatus() {
  const { online, pending } = useStore()
  const deviceOnline = useSyncExternalStore(subscribeNetwork, () => navigator.onLine, () => true)
  // Only worth a line when something is off or still unsent.
  if (online && pending === 0) return null
  return (
    <p role="status" className="runner-status">
      <span className="led" aria-hidden="true" />
      <span>{connectionLabel(online, deviceOnline)}</span>
      {pending > 0 && <span className="ml-auto text-faint">전송 대기 {pending}개</span>}
    </p>
  )
}

export function UpdatePrompt() {
  if (!useUpdateReady()) return null
  return (
    <div role="status" className="update-prompt fixed inset-x-4 z-[60] ml-auto flex items-center gap-3 rounded-xl border border-border bg-popover p-3 pl-4 text-sm md:left-auto md:max-w-md">
      <p className="flex-1">새 버전이 있습니다.</p>
      <Button onClick={reopenWithUpdate}>다시 열기</Button>
    </div>
  )
}

export function MutationToast() {
  const { toast, toastInfo } = useStore()
  if (!toast) return null
  return (
    <div className="mutation-toast fixed inset-x-4 bottom-24 z-[60] ml-auto flex items-start gap-2 rounded-xl border border-border bg-popover p-4 text-sm md:bottom-4 md:left-auto md:max-w-md">
      {toastInfo
        ? <p role="status" className="whitespace-pre-line">{toast}</p>
        : <p role="alert" className="whitespace-pre-line text-destructive">실패: {toast}</p>}
      <Button variant="ghost" size="icon" aria-label="닫기" onClick={store.dismissToast}><X aria-hidden strokeWidth={1.5} /></Button>
    </div>
  )
}
