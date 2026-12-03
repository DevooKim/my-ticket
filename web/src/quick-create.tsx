import { useRef, useState, type FormEvent, type ReactElement } from 'react'
import { useLocation, useNavigate } from '@tanstack/react-router'
import { User } from 'lucide-react'
import { AssignFields } from './assign-fields'
import { insertAt, uploadErrors, uploadWhenOnServer, withoutImages } from './attachments'
import { AutoTextarea, submitKey } from './auto-textarea'
import { Button } from './components/ui/button'
import { AttachButton, useHeldImages } from './image-field'
import { actorChoices, projectChoices, statusChoices, useBotPlaces } from './issue-list'
import { ActorName, Picker, ProjectName, Sheet, StatusIcon, statuses } from './issue-ui'
import { select } from './selection'
import { useAfterSheets } from './sheet-history'
import { store, useRows, useStore } from './store/hooks'
import { uuid7, type Status } from './store/model'

const modifier = /Mac|iPhone|iPad/.test(navigator.userAgent) ? '⌘' : 'Ctrl'

// The issue reaches the server after the form has closed. Images that fail to upload come out of the description.
async function sendImages(issue: string, description: string, images: readonly (readonly [string, File])[]) {
  const failed: string[] = []
  let reason: string | undefined
  for (const [id, file] of images) {
    const result = await uploadWhenOnServer(issue, file, id)
    if ('error' in result) {
      failed.push(id)
      reason ??= result.error
    }
  }
  if (!failed.length) return
  store.notify(reason ?? uploadErrors.failed)
  await store.request('issue.update', { id: issue, patch: { description: withoutImages(description, failed) } })
}

export function QuickCreate({ open, onOpenChange, preferredProject, trigger, onCreated }: { open: boolean; onOpenChange: (open: boolean) => void; preferredProject?: string; trigger: ReactElement; onCreated: () => void }) {
  const navigate = useNavigate()
  const afterSheets = useAfterSheets()
  const { online } = useStore()
  const { pathname } = useLocation()
  const projects = useRows('projects').filter(project => project.archived_at == null)
  const actors = useRows('actors')
  const bots = useRows('bots')
  const places = useBotPlaces()
  const [title, setTitle] = useState('')
  const [description, setDescription] = useState('')
  const area = useRef<HTMLTextAreaElement>(null)
  const images = useHeldImages(area, (markdown, caret) => setDescription(current => insertAt(current, caret, markdown).value))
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
    const text = description.trim()
    const quoted = images.quoted(text)
    // The create waits in the outbox until the socket is back, and the uploads need the issue on the server.
    if (quoted.length && !online) {
      store.notify(uploadErrors.offline)
      return
    }
    setBusy(true)
    const id = uuid7()
    const ok = await store.request('issue.create', {
      id, title: title.trim(), project_id: project.id, status, assignee_id: actor?.id ?? null,
      ...(text ? { description: text } : {}),
      ...(bot && !bot.model && model.trim() ? { assign_model: model.trim() } : {}),
      ...(bot && !bot.effort && effort.trim() ? { assign_effort: effort.trim() } : {}),
    })
    setBusy(false)
    if (!ok) return
    setTitle('')
    setDescription('')
    images.clear()
    setProjectId('')
    setAssignee('')
    setStatus('backlog')
    setModel('')
    setEffort('')
    onOpenChange(false)
    // The new issue is the one the next keystroke should act on (assign, move).
    select(id)
    onCreated()
    if (quoted.length) void sendImages(id, text, quoted)
    if (pathname !== `/projects/${project.id}` && pathname !== '/issues') {
      await afterSheets()
      void navigate({ to: '/issues' })
    }
  }

  return <Sheet title="새 이슈" open={open} onOpenChange={onOpenChange} trigger={trigger} panelClass="create-sheet" quiet>
    {project ? <form onSubmit={submit} className="grid gap-4" onKeyDown={event => {
      // The button promises this key, so it works from the title and the badges too.
      if (submitKey(event)) { event.preventDefault(); event.currentTarget.requestSubmit() }
    }}>
      <input className="field create-title" name="title" aria-label="제목" placeholder="제목" autoComplete="off" autoFocus required value={title} onChange={event => setTitle(event.target.value)} />
      <AutoTextarea ref={area} className="create-description" name="description" aria-label="설명" placeholder="설명 추가" rows={2} value={description}
        onChange={event => setDescription(event.target.value)} {...images.bind} />
      <div className="flex flex-wrap items-center gap-2">
        <Picker label="상태" choices={statusChoices} selected={status} trigger={<><StatusIcon status={status} />{statuses[status]}</>} onSelect={id => setStatus(id as Status)} />
        <Picker label="담당자" choices={actorChoices(actors, places)} selected={assignee} trigger={actor ? <ActorName actor={actor} /> : <><User />담당자 없음</>} onSelect={id => { setAssignee(id); setModel(''); setEffort('') }} />
        <Picker label="프로젝트" choices={projectChoices(projects)} selected={project.id} trigger={<ProjectName project={project} />} onSelect={setProjectId} />
      </div>
      {bot && (!bot.model || !bot.effort) && <div className="flex flex-wrap gap-2">
        <AssignFields bot={bot} model={model} effort={effort} onModel={setModel} onEffort={setEffort} />
      </div>}
      <div className="flex items-center gap-2">
        <AttachButton busy={false} onFiles={images.add} />
        {bot && status === 'todo' && <span className="create-hint">할 일로 등록하면 바로 실행됩니다</span>}
        <Button type="submit" size="lg" className={`create-submit ${bot && status === 'todo' ? '' : 'ml-auto'}`} disabled={busy || !title.trim()}>등록<kbd className="kbd" aria-hidden="true">{modifier}↵</kbd></Button>
      </div>
    </form> : <p className="text-muted-foreground">프로젝트 없음</p>}
  </Sheet>
}
