import { useState, type FormEvent, type ReactElement } from 'react'
import { useLocation, useNavigate } from '@tanstack/react-router'
import { User } from 'lucide-react'
import { Button } from './components/ui/button'
import { actorChoices, projectChoices, statusChoices } from './issue-list'
import { ActorName, Picker, ProjectName, Sheet, StatusIcon, statuses } from './issue-ui'
import { select } from './selection'
import { useAfterSheets } from './sheet-history'
import { store, useRows } from './store/hooks'
import { uuid7, type Status } from './store/model'

export function QuickCreate({ open, onOpenChange, preferredProject, trigger, onCreated }: { open: boolean; onOpenChange: (open: boolean) => void; preferredProject?: string; trigger: ReactElement; onCreated: () => void }) {
  const navigate = useNavigate()
  const afterSheets = useAfterSheets()
  const { pathname } = useLocation()
  const projects = useRows('projects').filter(project => project.archived_at == null)
  const actors = useRows('actors')
  const bots = useRows('bots')
  const [title, setTitle] = useState('')
  const [projectId, setProjectId] = useState('')
  const [assignee, setAssignee] = useState('')
  const [status, setStatus] = useState<Status>('backlog')
  const [model, setModel] = useState('')
  const [effort, setEffort] = useState('')
  const [busy, setBusy] = useState(false)
  const project = projects.find(item => item.id === projectId) ?? projects.find(item => item.id === preferredProject) ?? projects[0]
  const actor = actors.find(item => item.id === assignee)
  const bot = bots.find(item => item.actor_id === assignee)

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!project || !title.trim() || busy) return
    setBusy(true)
    const id = uuid7()
    const ok = await store.request('issue.create', {
      id, title: title.trim(), project_id: project.id, status, assignee_id: actor?.id ?? null,
      ...(bot && !bot.model && model.trim() ? { assign_model: model.trim() } : {}),
      ...(bot && !bot.effort && effort.trim() ? { assign_effort: effort.trim() } : {}),
    })
    setBusy(false)
    if (!ok) return
    setTitle('')
    setProjectId('')
    setAssignee('')
    setStatus('backlog')
    setModel('')
    setEffort('')
    onOpenChange(false)
    // The new issue is the one the next keystroke should act on (assign, move).
    select(id)
    onCreated()
    if (pathname !== `/projects/${project.id}` && pathname !== '/issues') {
      await afterSheets()
      void navigate({ to: '/issues' })
    }
  }

  return <Sheet title="새 이슈" open={open} onOpenChange={onOpenChange} trigger={trigger} panelClass="create-sheet" quiet>
    {project ? <form onSubmit={submit} className="grid gap-4">
      <input className="field create-title" name="title" aria-label="제목" placeholder="제목" autoComplete="off" autoFocus required value={title} onChange={event => setTitle(event.target.value)} />
      <div className="flex flex-wrap items-center gap-2">
        <Picker label="상태" choices={statusChoices} selected={status} trigger={<><StatusIcon status={status} />{statuses[status]}</>} onSelect={id => setStatus(id as Status)} />
        <Picker label="담당자" choices={actorChoices(actors)} selected={assignee} trigger={actor ? <ActorName actor={actor} /> : <><User />담당자 없음</>} onSelect={id => { setAssignee(id); setModel(''); setEffort('') }} />
        <Picker label="프로젝트" choices={projectChoices(projects)} selected={project.id} trigger={<ProjectName project={project} />} onSelect={setProjectId} />
      </div>
      {bot && (!bot.model || !bot.effort) && <div className="flex flex-wrap gap-2">
        {!bot.model && <input className="field" aria-label="모델" placeholder="모델" value={model} onChange={event => setModel(event.target.value)} />}
        {!bot.effort && <input className="field" aria-label="Effort" placeholder="Effort" value={effort} onChange={event => setEffort(event.target.value)} />}
      </div>}
      <Button type="submit" size="lg" className="justify-self-end" disabled={busy || !title.trim()}>등록</Button>
    </form> : <p className="text-muted-foreground">프로젝트 없음</p>}
  </Sheet>
}
