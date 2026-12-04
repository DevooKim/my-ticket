import { useState } from 'react'
import { Popover } from '@base-ui/react/popover'
import { Check, ChevronsUpDown, LogOut, Plus } from 'lucide-react'
import { currentAccount } from './account'
import { Confirm } from './confirm'
import { Sheet } from './issue-ui'
import { workspaceName, refreshWorkspaces, selectWorkspace, useWorkspaces } from './workspaces'
import { store } from './store/hooks'
import { useAfterSheets } from './sheet-history'

export const logoutDescription = '이 워크스페이스의 알림 구독, 받아 둔 데이터, 최근 연 이슈 목록을 지웁니다.'

export function WorkspaceDot({ color }: { color: string }) {
  return <span className="workspace-dot" aria-hidden="true" style={{ backgroundColor: `var(${color})` }} />
}

export function WorkspaceSwitcher({ phone }: { phone: boolean }) {
  const workspaces = useWorkspaces()
  const active = workspaces.find(workspace => workspace.id === currentAccount())
  const [open, setOpen] = useState(false)
  const [confirm, setConfirm] = useState(false)
  const afterSheets = useAfterSheets()
  if (!active) return null
  const change = (next: boolean) => {
    setOpen(next)
    if (next) void refreshWorkspaces().catch(() => {})
  }
  const afterClose = async (run: () => void) => {
    change(false)
    await afterSheets()
    run()
  }
  const trigger = <button type="button" className="workspace-trigger" aria-label={`워크스페이스 전환 · ${workspaceName(active)}`}>
    <WorkspaceDot color={active.color} /><span className="truncate">{workspaceName(active)}</span><ChevronsUpDown />
  </button>
  const content = <div className="workspace-menu">
    {workspaces.map(workspace => <button key={workspace.id} type="button" className="workspace-row" aria-current={active.id === workspace.id ? 'true' : undefined}
      onClick={() => { void afterClose(() => { if (active.id !== workspace.id) selectWorkspace(workspace.id) }) }}>
      <WorkspaceDot color={workspace.color} />
      <span className="min-w-0 flex-1"><span className="block truncate">{workspaceName(workspace)}</span><span className="block truncate font-mono text-faint">{workspace.login}</span></span>
      {active.id === workspace.id ? <Check /> : workspace.expired ? <span className="text-faint">로그인 필요</span>
        : workspace.inbox > 0 ? <span className="font-mono text-brand">{workspace.inbox}</span> : null}
    </button>)}
    <div className="workspace-actions">
      <button type="button" className="workspace-row" onClick={() => { void afterClose(() => location.assign('/login')) }}><Plus />워크스페이스 추가</button>
      <button type="button" className="workspace-row" onClick={() => { void afterClose(() => setConfirm(true)) }}><LogOut />로그아웃</button>
    </div>
  </div>
  return <>
    {phone ? <Sheet title="워크스페이스 전환" quiet open={open} onOpenChange={change} trigger={trigger}>{content}</Sheet>
      : <Popover.Root open={open} onOpenChange={change}>
        <Popover.Trigger render={trigger} />
        <Popover.Portal><Popover.Positioner side="top" align="start" sideOffset={8} collisionPadding={12} className="z-50">
          <Popover.Popup aria-label="워크스페이스 전환" className="solid-popup bg-popover workspace-popover">{content}</Popover.Popup>
        </Popover.Positioner></Popover.Portal>
      </Popover.Root>}
    <Confirm title="로그아웃할까요?" open={confirm} onOpenChange={setConfirm} confirmLabel="로그아웃" onConfirm={() => { void store.logout() }}>
      <p className="text-muted-foreground">{logoutDescription}</p>
    </Confirm>
  </>
}
