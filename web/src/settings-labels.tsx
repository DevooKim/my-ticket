import { useState, type KeyboardEvent } from 'react'
import { Confirm } from './confirm'
import { Dot, colors } from './issue-ui'
import { Group, RowMenu } from './settings-ui'
import { store, useRows } from './store/hooks'
import { uuid7, type Project, type Row } from './store/model'

function NewLabel({ project, count, locked }: { project: Project; count: number; locked: boolean }) {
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
    <input className="field set-grow set-inline" aria-label={`${project.name} 새 라벨`} placeholder="새 라벨 이름을 쓰고 Enter" autoComplete="off" value={name} disabled={locked}
      onChange={event => setName(event.target.value)} onKeyDown={event => { if (event.key === 'Enter') { event.preventDefault(); void create() } }} />
  </div>
}

function LabelRow({ label, locked }: { label: Row; locked: boolean }) {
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
    {locked ? <span className="set-grow text-faint">{String(label.name)}</span> : editing
      ? <input className="field set-grow set-inline" aria-label="라벨 이름" autoFocus autoComplete="off" value={name} onChange={event => setName(event.target.value)} onKeyDown={keys} onBlur={save} />
      : <button type="button" className="set-grow set-name" onClick={() => { setName(String(label.name)); setEditing(true) }}>{String(label.name)}</button>}
    {!locked && <RowMenu label={`${String(label.name)} 메뉴`} items={[
      ...colors.map(([colorName, color]) => ({
        label: colorName, icon: <Dot color={color} />, checked: color === label.color,
        onSelect: () => { if (color !== label.color) void store.request('label.update', { id: label.id, patch: { color } }) },
      })),
      'separator',
      { label: '삭제', destructive: true, onSelect: () => setConfirm(true) },
    ]} />}
    <Confirm title="라벨을 삭제할까요?" confirmLabel="삭제" open={confirm} onOpenChange={setConfirm} onConfirm={() => { void store.request('label.delete', { id: label.id }) }}>
      <p className="text-muted-foreground"><span className="font-medium">{String(label.name)}</span></p>
    </Confirm>
  </div>
}

export function LabelSettings({ project, locked }: { project: Project; locked: boolean }) {
  const labels = useRows('labels').filter(label => label.project_id === project.id)
  return <Group title="라벨">
    <NewLabel project={project} count={labels.length} locked={locked} />
    {labels.map(label => <LabelRow key={`${String(label.id)}:${String(label.name)}`} label={label} locked={locked} />)}
  </Group>
}
