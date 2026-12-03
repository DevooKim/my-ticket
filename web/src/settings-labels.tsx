import { useState, type KeyboardEvent } from 'react'
import { currentAccount } from './account'
import { Confirm } from './confirm'
import { Dot, ProjectName, colors } from './issue-ui'
import { AreaHead, Group, RowMenu } from './settings-ui'
import { store, useRows } from './store/hooks'
import { uuid7, type Project, type Row } from './store/model'

function NewLabel({ project, count }: { project: Project; count: number }) {
  const [name, setName] = useState('')
  const [busy, setBusy] = useState(false)
  // New labels take the colors in turn so a fresh list is not all one color.
  const color = colors[count % colors.length]?.[1] ?? colors[0][1]
  async function create() {
    const value = name.trim()
    if (!value || busy) return
    setBusy(true)
    if (await store.request('label.create', { id: uuid7(), project_id: project.id, name: value, color })) setName('')
    setBusy(false)
  }
  return <div className="set-row">
    <Dot color={color} />
    <input className="field set-grow set-inline" aria-label={`${project.name} 새 라벨`} placeholder="새 라벨 이름을 쓰고 Enter" autoComplete="off" value={name}
      onChange={event => setName(event.target.value)} onKeyDown={event => { if (event.key === 'Enter') { event.preventDefault(); void create() } }} />
  </div>
}

function LabelRow({ label }: { label: Row }) {
  const [editing, setEditing] = useState(false)
  const [name, setName] = useState(String(label.name))
  const [confirm, setConfirm] = useState(false)
  function save() {
    const value = name.trim()
    setEditing(false)
    if (value && value !== label.name) void store.request('label.update', { id: label.id, patch: { name: value } })
    else setName(String(label.name))
  }
  const keys = (event: KeyboardEvent<HTMLInputElement>) => {
    if (event.key === 'Enter') { event.preventDefault(); save() }
    if (event.key === 'Escape') { event.preventDefault(); setName(String(label.name)); setEditing(false) }
  }
  return <div className="set-row">
    <Dot color={label.color} />
    {editing
      ? <input className="field set-grow set-inline" aria-label="라벨 이름" autoFocus autoComplete="off" value={name} onChange={event => setName(event.target.value)} onKeyDown={keys} onBlur={save} />
      : <button type="button" className="set-grow set-name" onClick={() => { setName(String(label.name)); setEditing(true) }}>{String(label.name)}</button>}
    <RowMenu label={`${String(label.name)} 메뉴`} items={[
      ...colors.map(([colorName, color]) => ({
        label: colorName, icon: <Dot color={color} />, checked: color === label.color,
        onSelect: () => { if (color !== label.color) void store.request('label.update', { id: label.id, patch: { color } }) },
      })),
      'separator',
      { label: '삭제', destructive: true, onSelect: () => setConfirm(true) },
    ]} />
    <Confirm title="라벨을 삭제할까요?" confirmLabel="삭제" open={confirm} onOpenChange={setConfirm} onConfirm={() => { void store.request('label.delete', { id: label.id }) }}>
      <p className="text-muted-foreground"><span className="font-medium">{String(label.name)}</span></p>
    </Confirm>
  </div>
}

// Labels belong to a project (SPEC §10.2): one card per project the account
// is a member of, archived ones left out.
export function LabelSettings() {
  const labels = useRows('labels')
  const account = currentAccount()
  const members = useRows('project_members').filter(member => account == null || member.actor_id === account)
  const projects = useRows('projects').filter(project => project.archived_at == null && members.some(member => member.project_id === project.id)) as Project[]
  return <div className="settings-stack">
    <AreaHead title="라벨" />
    {projects.map(project => {
      const own = labels.filter(label => label.project_id === project.id)
      return <Group key={project.id} title={<ProjectName project={project} />}>
        <NewLabel project={project} count={own.length} />
        {own.map(label => <LabelRow key={`${String(label.id)}:${String(label.name)}`} label={label} />)}
      </Group>
    })}
    {projects.length === 0 && <Group><p className="set-row text-muted-foreground">프로젝트 없음</p></Group>}
  </div>
}
