import { useState, type FormEvent } from 'react'
import { useNavigate } from '@tanstack/react-router'
import { UserPlus } from 'lucide-react'
import { currentAccount } from './account'
import { api, ApiError } from './api'
import { Button } from './components/ui/button'
import { Confirm } from './confirm'
import { Group, RowMenu } from './settings-ui'
import { store, useRows } from './store/hooks'
import { object, rejectionText, uuid7, type Project, type Row } from './store/model'

type Ask = { kind: 'remove' | 'transfer'; member: Row; name: string }

function MemberRow({ member, actor, me, owner, onAsk }: { member: Row; actor?: Row; me: boolean; owner: boolean; onAsk: (ask: Ask) => void }) {
  const name = String(actor?.name ?? '')
  const role = member.role === 'owner'
  return <div className="set-row">
    <span className="actor-tag rounded-full account-mark" aria-hidden="true">{name.slice(0, 1)}</span>
    <div className="set-grow">
      <span className="truncate">{name}{me && <span className="text-muted-foreground"> (나)</span>}</span>
      {typeof actor?.login === 'string' && <span className="set-sub font-mono">{actor.login}</span>}
    </div>
    <span className="set-value">{role ? '소유자' : '멤버'}</span>
    {owner && !role ? <RowMenu label={`${name} 메뉴`} items={[
      { label: '소유자 넘기기', onSelect: () => onAsk({ kind: 'transfer', member, name }) },
      { label: '내보내기', destructive: true, onSelect: () => onAsk({ kind: 'remove', member, name }) },
    ]} /> : <span className="set-menu-slot" aria-hidden="true" />}
  </div>
}

// Adding needs the server to find the login, so it is sent now rather than queued, and the typed
// login stays when it is refused. The member row then arrives with the resync (SPEC §7.7).
async function addMember(project: string, login: string): Promise<string | undefined> {
  try {
    const data = await api('POST', '/api/mutations', { mutations: [{ id: uuid7(), name: 'project.member.add', args: { id: uuid7(), project_id: project, login } }] })
    const result = object(data) && Array.isArray(data.results) ? data.results[0] : undefined
    if (object(result) && result.ok === true) return undefined
    return rejectionText(object(result) && typeof result.error === 'string' ? result.error : '')
  } catch (error) {
    return error instanceof ApiError && error.reason ? rejectionText(error.reason) : '서버가 거절했습니다'
  }
}

// The add row: the exact login only, so nobody can browse the server's accounts (SPEC §13.4).
function AddMember({ project }: { project: Project }) {
  const [open, setOpen] = useState(false)
  const [login, setLogin] = useState('')
  const [busy, setBusy] = useState(false)
  const local = project.merge_via !== 'github'
  async function add(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!login.trim() || busy || local) return
    setBusy(true)
    const error = await addMember(project.id, login.trim())
    setBusy(false)
    if (error === undefined) { setLogin(''); setOpen(false) }
    else store.notify(error)
  }
  if (!open) return <div className="set-row">
    <Button type="button" variant="outline" className="mobile-control" onClick={() => setOpen(true)}><UserPlus />멤버 추가</Button>
  </div>
  return <form className="set-row set-wrap" onSubmit={add} noValidate>
    <label className="set-grow">
      <span className="sr-only">아이디</span>
      <input className="field font-mono" value={login} placeholder="아이디" aria-label="아이디" autoComplete="off" autoCapitalize="none" spellCheck={false} autoFocus
        onChange={event => setLogin(event.target.value)} />
    </label>
    <div className="flex gap-2">
      <Button type="button" variant="outline" className="mobile-control" onClick={() => { setOpen(false); setLogin('') }}>취소</Button>
      <Button type="submit" className="mobile-control" disabled={busy || local || !login.trim()}>추가</Button>
    </div>
    {local && <p role="status" className="set-span w-full text-status-ask">멤버가 있는 프로젝트는 GitHub PR로만 머지합니다. 먼저 GitHub 저장소를 연결하세요</p>}
  </form>
}

// The members card heads a project's settings (SPEC §10.2 "프로젝트 멤버"). The
// owner adds, removes and hands over; a member may only leave.
export function MembersGroup({ project }: { project: Project }) {
  const navigate = useNavigate()
  const actors = useRows('actors')
  const me = currentAccount() ?? ''
  const members = useRows('project_members').filter(member => member.project_id === project.id)
  const byId = new Map(actors.map(actor => [String(actor.id), actor]))
  const owner = project.owner_id === me
  const [ask, setAsk] = useState<Ask>()
  const [leaving, setLeaving] = useState(false)
  const ordered = [...members].sort((a, b) => Number(b.role === 'owner') - Number(a.role === 'owner')
    || String(byId.get(String(a.actor_id))?.name ?? '').localeCompare(String(byId.get(String(b.actor_id))?.name ?? ''), 'ko'))
  return <Group title="멤버">
    {ordered.map(member => <MemberRow key={String(member.id)} member={member} actor={byId.get(String(member.actor_id))}
      me={member.actor_id === me} owner={owner} onAsk={setAsk} />)}
    {owner ? <AddMember project={project} /> : <div className="set-row">
      <span className="set-grow" />
      <Button type="button" variant="destructive" className="mobile-control" onClick={() => setLeaving(true)}>프로젝트 나가기</Button>
    </div>}
    <Confirm title={ask?.kind === 'transfer' ? `${ask.name} 님에게 소유자를 넘길까요?` : `${ask?.name ?? ''} 님을 내보낼까요?`}
      confirmLabel={ask?.kind === 'transfer' ? '넘기기' : '내보내기'} open={ask !== undefined} onOpenChange={open => { if (!open) setAsk(undefined) }}
      onConfirm={() => {
        if (!ask) return
        if (ask.kind === 'transfer') void store.request('project.transfer', { id: project.id, actor_id: ask.member.actor_id })
        else void store.request('project.member.remove', { project_id: project.id, actor_id: ask.member.actor_id })
      }}>
      <p className="text-muted-foreground">{ask?.kind === 'transfer'
        ? '공통 설정과 멤버 관리는 새 소유자만 할 수 있습니다.'
        : '이 사람의 봇이 하던 실행은 취소되고, 이 사람과 그 봇이 담당인 이슈는 담당자 없음이 됩니다. 쓴 이슈와 댓글은 남습니다.'}</p>
    </Confirm>
    <Confirm title="프로젝트에서 나갈까요?" confirmLabel="나가기" open={leaving} onOpenChange={setLeaving} onConfirm={() => {
      // The project leaves this device with the resync; the list is where to stand meanwhile.
      void store.request('project.leave', { id: project.id }).then(ok => { if (ok) void navigate({ to: '/settings/projects' }) })
    }}>
      <p className="text-muted-foreground">내 봇의 실행은 취소되고, 나와 내 봇이 담당인 이슈는 담당자 없음이 됩니다.</p>
    </Confirm>
  </Group>
}
