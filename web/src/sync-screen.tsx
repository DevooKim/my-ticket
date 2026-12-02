import { useMemo, useState, type FormEvent } from 'react'
import { Plus, X } from 'lucide-react'
import { Button } from './components/ui/button'
import { login } from './store/client'
import { store, useIssues, useRows, useStore } from './store/hooks'
import { issueNumber, uuid7, type Status } from './store/model'

const statuses: Record<Status, string> = {
  backlog: '백로그', todo: '할 일', in_progress: '진행 중', in_review: '확인 필요', done: '완료', canceled: '취소',
}
const input = 'h-9 min-w-0 rounded-md border border-border bg-background px-2 text-sm'
const pageSize = 50

function Login() {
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

  return (
    <form className="grid max-w-80 gap-4 py-4" onSubmit={submit}>
      <label className="grid gap-2 text-sm">비밀번호<input className={input} name="password" type="password" autoComplete="current-password" required /></label>
      <Button type="submit" size="lg" disabled={busy}>로그인</Button>
      {error && <p role="alert" className="text-sm text-destructive">로그인 실패</p>}
    </form>
  )
}

export function ConnectionStatus() {
  const { online, pending } = useStore()
  return (
    <p role="status" className="flex flex-wrap gap-x-2 text-[13px]/4 text-muted-foreground">
      <span>{online ? '온라인' : '다시 연결 중'}</span>
      {pending > 0 && <span>보낼 것 {pending}개</span>}
    </p>
  )
}

export function MutationToast() {
  const { toast } = useStore()
  if (!toast) return null
  return (
    <div className="fixed inset-x-4 bottom-4 z-10 ml-auto flex items-start gap-2 rounded-xl border border-border bg-popover p-4 text-sm sm:left-auto sm:max-w-md">
      <p role="alert" className="whitespace-pre-line text-destructive">실패: {toast}</p>
      <Button variant="ghost" size="icon-sm" aria-label="닫기" onClick={store.dismissToast}><X aria-hidden strokeWidth={1.5} /></Button>
    </div>
  )
}

function IssueList() {
  const projects = useRows('projects')
  const projectMap = useMemo(() => new Map(projects.map(project => [project.id, project])), [projects])
  const issues = useIssues()
  const sorted = useMemo(() => [...issues].sort((a, b) => a.created_at < b.created_at ? 1 : a.created_at > b.created_at ? -1 : b.id.localeCompare(a.id)), [issues])
  const [page, setPage] = useState(0)
  const current = Math.min(page, Math.max(0, Math.ceil(sorted.length / pageSize) - 1))

  async function create(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const form = event.currentTarget
    const data = new FormData(form)
    const title = String(data.get('title')).trim()
    if (title && await store.request('issue.create', { id: uuid7(), title, project_id: data.get('project_id') })) {
      form.reset()
      setPage(0)
    }
  }

  return (
    <>
      {projects.length > 0 && (
        <form className="grid grid-cols-[minmax(0,1fr)_auto] gap-2 py-4 sm:flex" onSubmit={create}>
          <select className={`${input} col-span-2`} name="project_id" aria-label="프로젝트">
            {projects.map(project => <option key={project.id} value={project.id}>{project.name}</option>)}
          </select>
          <input className={`${input} sm:w-64`} name="title" aria-label="제목" placeholder="제목" required />
          <Button type="submit" size="lg"><Plus aria-hidden strokeWidth={1.5} />새 이슈</Button>
        </form>
      )}
      <ul aria-label="이슈" className="divide-y divide-white/8 rounded-xl bg-[var(--panel)]">
        {sorted.slice(current * pageSize, (current + 1) * pageSize).map(issue => (
          <li key={issue.id} className="flex h-[52px] items-center gap-3 px-4 text-sm sm:h-9">
            <span className="shrink-0 font-mono text-[13px]/4 text-faint">{issueNumber(issue, projectMap.get(issue.project_id))}</span>
            <span className="flex-1 truncate" title={issue.title}>{issue.title}</span>
            <select className="h-8 shrink-0 rounded-md border border-border bg-background px-2 text-[13px]/4" aria-label={`${issue.title} 상태`} value={issue.status}
              onChange={event => { void store.request('issue.update', { id: issue.id, patch: { status: event.currentTarget.value } }) }}>
              {Object.entries(statuses).map(([value, label]) => <option key={value} value={value}>{label}</option>)}
            </select>
          </li>
        ))}
      </ul>
      <nav aria-label="이슈" className="flex items-center justify-between py-4 text-sm text-muted-foreground">
        <span>이슈 {sorted.length}개</span>
        <div className="flex gap-2">
          <Button variant="outline" disabled={current === 0} onClick={() => setPage(current - 1)}>이전</Button>
          <Button variant="outline" disabled={(current + 1) * pageSize >= sorted.length} onClick={() => setPage(current + 1)}>다음</Button>
        </div>
      </nav>
    </>
  )
}

export function SyncScreen() {
  const { ready, loginRequired } = useStore()
  return (
    <main className="px-4 sm:px-6">
      <header className="flex h-14 items-center justify-between gap-2 border-b border-border">
        <h1 className="text-xl font-medium">{loginRequired ? '로그인' : '이슈'}</h1>
        {!loginRequired && (
          <div className="flex items-center gap-2 sm:gap-4">
            <ConnectionStatus />
            <Button variant="outline" onClick={() => void store.logout()}>로그아웃</Button>
          </div>
        )}
      </header>
      {loginRequired ? <Login /> : ready && <IssueList />}
      <MutationToast />
    </main>
  )
}
