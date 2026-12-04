import { useMemo, useRef, useState, type ReactNode } from 'react'
import { Dialog } from '@base-ui/react/dialog'
import { useNavigate } from '@tanstack/react-router'
import { Command } from 'cmdk'
import { Bot, Check, CircleDot, Folder, Inbox, Lock, Plus, Search, Settings, Signal, User } from 'lucide-react'
import { Confirm } from './confirm'
import { assigneeChoices, priorityChoices, statusChoices, updateIssue, useBotPlaces } from './issue-list'
import { ProjectName, StatusIcon, type Choice } from './issue-ui'
import { shortcutList } from './keys'
import { readRecent } from './recent'
import { currentAccount } from './account'
import { workspaceName, selectWorkspace, useWorkspaces } from './workspaces'
import { WorkspaceDot } from './workspace-switcher'
import { assigneeLockReason, cancelEffects, isOpenRun, reassignConfirm, type ReassignPrompt } from './runs'
import { buildIndex, search } from './search'
import { select } from './selection'
import type { PaletteMode } from './shortcuts'
import { useIssues, useRows } from './store/hooks'
import { issueNumber, issueRef, type Issue } from './store/model'

type Props = { mode: PaletteMode; target?: string; onMode: (mode: PaletteMode) => void; onClose: () => void; onCreate: () => void; onHelp: () => void }
type PendingConfirm = { issue: Issue; id: string; prompt: ReassignPrompt }

const fold = (text: string) => text.normalize('NFC').toLowerCase()
const maxIssues = 20
const hint = (label: string) => shortcutList.find(item => item.label === label)?.keys.join('')

function Item({ value, onSelect, children, keys }: { value: string; onSelect: () => void; children: ReactNode; keys?: string }) {
  return <Command.Item value={value} onSelect={onSelect}>{children}{keys && <kbd className="kbd ml-auto">{keys}</kbd>}</Command.Item>
}

const propertyTitle = { status: '상태', assignee: '담당자', priority: '우선순위' } as const

function Palette({ mode, target, onMode, onClose, onCreate, onHelp, onConfirmReassign }: Props & { onConfirmReassign: (next: PendingConfirm) => void }) {
  const navigate = useNavigate()
  const issues = useIssues()
  const projects = useRows('projects')
  const comments = useRows('comments')
  const actors = useRows('actors')
  const runs = useRows('runs')
  const places = useBotPlaces()
  const members = useRows('project_members')
  const workspaces = useWorkspaces()
  const [text, setText] = useState('')
  // Hangul is composed jamo by jamo; results follow finished text only, so the list does not jump under the cursor.
  const [query, setQuery] = useState('')
  const composing = useRef(false)
  const issue = issues.find(item => item.id === target)
  const index = useMemo(() => buildIndex(issues, comments, projects), [issues, comments, projects])
  const projectMap = useMemo(() => new Map(projects.map(project => [project.id, project])), [projects])
  const needle = fold(query.trim())
  const matches = (label: string) => !needle || fold(label).includes(needle)

  const openIssue = (item: Issue) => {
    select(item.id)
    onClose()
    void navigate({ to: '/issue/$ref', params: { ref: issueRef(item, projectMap.get(item.project_id)) } })
  }
  const go = (to: '/' | '/issues' | '/bots' | '/search' | '/settings') => () => { onClose(); void navigate({ to }) }
  const input = (placeholder: string) => <div className="palette-search"><Search />
    <Command.Input autoFocus placeholder={placeholder} aria-label={placeholder} value={text}
      onValueChange={value => { setText(value); if (!composing.current) setQuery(value) }}
      onCompositionStart={() => { composing.current = true }}
      onCompositionEnd={event => { composing.current = false; setQuery(event.currentTarget.value) }} />
  </div>

  if (mode !== 'root') {
    if (!issue) return null
    const openRun = runs.find(run => run.issue_id === issue.id && isOpenRun(run))
    const lockReason = mode === 'assignee' ? assigneeLockReason(openRun, actors, currentAccount()) : undefined
    if (lockReason) {
      return <div className="palette-locked">
        <p className="palette-target"><span className="issue-key">{issueNumber(issue, projectMap.get(issue.project_id))}</span><span className="truncate">{issue.title}</span></p>
        <p className="palette-locked-body"><Lock className="prop-lock-icon" aria-hidden /><span>{lockReason}</span></p>
      </div>
    }
    const choices: Record<typeof mode, { choices: readonly Choice[]; current: string; apply: (id: string) => Record<string, unknown> }> = {
      status: { choices: statusChoices, current: issue.status, apply: id => ({ status: id }) },
      assignee: { choices: assigneeChoices(actors, members, currentAccount() ?? '', issue.project_id, places), current: String(issue.assignee_id ?? ''), apply: id => ({ assignee_id: id || null }) },
      priority: { choices: priorityChoices, current: String(issue.priority ?? 0), apply: id => ({ priority: Number(id) }) },
    }
    const picked = choices[mode]
    const list = picked.choices.filter(choice => matches(choice.label))
    return <Command shouldFilter={false} label={propertyTitle[mode]} loop>
      <p className="palette-target"><span className="issue-key">{issueNumber(issue, projectMap.get(issue.project_id))}</span><span className="truncate">{issue.title}</span></p>
      {input(`${propertyTitle[mode]} 검색`)}
      <Command.List>
        <Command.Empty>검색 결과 없음</Command.Empty>
        {list.map(choice => <Item key={choice.id} value={`choice:${choice.id}`} onSelect={() => {
          if (choice.id !== picked.current) {
            if (mode === 'assignee' && openRun) {
              const nextActor = choice.id ? actors.find(actor => actor.id === choice.id) : undefined
              const childRuns = cancelEffects(issues, runs, issue.id).runs
              const prompt = reassignConfirm(openRun, nextActor, actors, childRuns, false, issue.status)
              if (prompt) {
                onConfirmReassign({ issue, id: choice.id, prompt })
                return
              }
            }
            updateIssue(issue, picked.apply(choice.id))
          }
          onClose()
        }}>{choice.content ?? choice.label}{choice.id === picked.current && <Check className="ml-auto" />}</Item>)}
      </Command.List>
    </Command>
  }

  const hits = needle ? search(index, query).slice(0, maxIssues).map(hit => hit.issue) : []
  const recents = needle ? [] : readRecent().flatMap(id => issues.find(item => item.id === id) ?? []).slice(0, 5)
  const row = (item: Issue) => <Item key={item.id} value={`issue:${item.id}`} onSelect={() => openIssue(item)}>
    <StatusIcon status={item.status} /><span className="issue-key">{issueNumber(item, projectMap.get(item.project_id))}</span><span className="truncate">{item.title}</span>
  </Item>
  const onIssue = [
    { label: '상태', icon: <CircleDot />, mode: 'status' as const },
    { label: '담당자', icon: <User />, mode: 'assignee' as const },
    { label: '우선순위', icon: <Signal />, mode: 'priority' as const },
  ].filter(command => matches(command.label))
  const nav = [
    { label: '확인함', icon: <Inbox />, to: '/' as const }, { label: '내 이슈', icon: <CircleDot />, to: '/issues' as const },
    { label: '봇', icon: <Bot />, to: '/bots' as const }, { label: '검색', icon: <Search />, to: '/search' as const },
    { label: '설정', icon: <Settings />, to: '/settings' as const },
  ].filter(command => matches(command.label))
  const otherWorkspaces = workspaces.filter(workspace => workspace.id !== currentAccount() &&
    (matches('워크스페이스 전환') || matches(workspaceName(workspace)) || matches(workspace.login ?? '')))
  const projectList = projects.filter(project => matches(project.name) || matches(project.key))
  const commands = [
    { label: '새 이슈', icon: <Plus />, run: onCreate, keys: hint('새 이슈') },
    { label: '단축키 목록', icon: <Search />, run: onHelp, keys: hint('단축키 목록') },
  ].filter(command => matches(command.label))
  return <Command shouldFilter={false} label="명령 팔레트" loop>
    {input('이슈 번호나 제목, 명령 검색')}
    <Command.List>
      <Command.Empty>검색 결과 없음</Command.Empty>
      {hits.length > 0 && <Command.Group heading="이슈">{hits.map(row)}</Command.Group>}
      {recents.length > 0 && <Command.Group heading="최근 본 이슈">{recents.map(row)}</Command.Group>}
      {issue && onIssue.length > 0 && <Command.Group heading={`선택한 이슈 ${issueNumber(issue, projectMap.get(issue.project_id))}`}>
        {onIssue.map(command => <Item key={command.mode} value={`on:${command.mode}`} keys={hint(command.label)} onSelect={() => onMode(command.mode)}>{command.icon}{command.label}</Item>)}
      </Command.Group>}
      {projectList.length > 0 && <Command.Group heading="프로젝트">
        {projectList.map(project => <Item key={project.id} value={`project:${project.id}`} onSelect={() => { onClose(); void navigate({ to: '/projects/$projectId', params: { projectId: project.id } }) }}><Folder /><ProjectName project={project} /><span className="issue-key ml-auto">{project.key}</span></Item>)}
      </Command.Group>}
      {nav.length > 0 && <Command.Group heading="이동">
        {nav.map(command => <Item key={command.to} value={`nav:${command.to}`} onSelect={go(command.to)}>{command.icon}{command.label}</Item>)}
      </Command.Group>}
      {(otherWorkspaces.length > 0 || matches('워크스페이스 추가') || matches('워크스페이스 전환')) && <Command.Group heading="워크스페이스 전환">
        {otherWorkspaces.map(workspace => <Item key={workspace.id} value={`workspace:${workspace.id}`} onSelect={() => selectWorkspace(workspace.id)}>
          <WorkspaceDot color={workspace.color} />{workspaceName(workspace)}{workspace.expired && <span className="ml-auto text-faint">로그인 필요</span>}
        </Item>)}
        {(matches('워크스페이스 추가') || matches('워크스페이스 전환')) && <Item value="workspace:add" onSelect={() => location.assign('/login')}><Plus />워크스페이스 추가</Item>}
      </Command.Group>}
      {commands.length > 0 && <Command.Group heading="명령">
        {commands.map(command => <Item key={command.label} value={`cmd:${command.label}`} keys={command.keys} onSelect={() => { onClose(); command.run() }}>{command.icon}{command.label}</Item>)}
      </Command.Group>}
    </Command.List>
  </Command>
}

export function CommandPalette(props: Props) {
  const [confirming, setConfirming] = useState<PendingConfirm>()
  if (confirming) {
    return <Confirm open title={confirming.prompt.title} confirmLabel="바꾸기" confirmVariant="default"
      onOpenChange={shown => { if (!shown) { setConfirming(undefined); props.onClose() } }}
      onConfirm={() => { updateIssue(confirming.issue, { assignee_id: confirming.id || null }); setConfirming(undefined); props.onClose() }}>
      <p className="text-muted-foreground">{confirming.prompt.body}</p>
      {confirming.prompt.children && <p className="text-muted-foreground">{confirming.prompt.children}</p>}
    </Confirm>
  }
  return <Dialog.Root open onOpenChange={open => { if (!open) props.onClose() }}>
    <Dialog.Portal>
      <Dialog.Backdrop className="sheet-scrim" />
      <Dialog.Viewport className="sheet-viewport palette-viewport">
        <Dialog.Popup className="solid-popup bg-popover palette-popup">
          <Dialog.Title className="sr-only">{props.mode === 'root' ? '명령 팔레트' : '속성 바꾸기'}</Dialog.Title>
          <Palette key={props.mode} {...props} onConfirmReassign={setConfirming} />
        </Dialog.Popup>
      </Dialog.Viewport>
    </Dialog.Portal>
  </Dialog.Root>
}
