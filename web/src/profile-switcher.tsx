import { useState } from 'react'
import { Popover } from '@base-ui/react/popover'
import { Check, ChevronsUpDown, LogOut, Plus } from 'lucide-react'
import { currentAccount } from './account'
import { Confirm } from './confirm'
import { Sheet } from './issue-ui'
import { profileName, refreshProfiles, selectProfile, useProfiles } from './profiles'
import { store } from './store/hooks'
import { useAfterSheets } from './sheet-history'

export const logoutDescription = '이 프로필의 알림 구독, 받아 둔 데이터, 최근 연 이슈 목록을 지웁니다.'

export function ProfileDot({ color }: { color: string }) {
  return <span className="profile-dot" aria-hidden="true" style={{ backgroundColor: `var(${color})` }} />
}

export function ProfileSwitcher({ phone }: { phone: boolean }) {
  const profiles = useProfiles()
  const active = profiles.find(profile => profile.id === currentAccount())
  const [open, setOpen] = useState(false)
  const [confirm, setConfirm] = useState(false)
  const afterSheets = useAfterSheets()
  if (!active) return null
  const change = (next: boolean) => {
    setOpen(next)
    if (next) void refreshProfiles().catch(() => {})
  }
  const afterClose = async (run: () => void) => {
    change(false)
    await afterSheets()
    run()
  }
  const trigger = <button type="button" className="profile-trigger" aria-label={`프로필 전환 · ${profileName(active)}`}>
    <ProfileDot color={active.color} /><span className="truncate">{profileName(active)}</span><ChevronsUpDown />
  </button>
  const content = <div className="profile-menu">
    {profiles.map(profile => <button key={profile.id} type="button" className="profile-row" aria-current={active.id === profile.id ? 'true' : undefined}
      onClick={() => { void afterClose(() => { if (active.id !== profile.id) selectProfile(profile.id) }) }}>
      <ProfileDot color={profile.color} />
      <span className="min-w-0 flex-1"><span className="block truncate">{profileName(profile)}</span><span className="block truncate font-mono text-faint">{profile.login}</span></span>
      {active.id === profile.id ? <Check /> : profile.expired ? <span className="text-faint">로그인 필요</span>
        : profile.inbox > 0 ? <span className="font-mono text-brand">{profile.inbox}</span> : null}
    </button>)}
    <div className="profile-actions">
      <button type="button" className="profile-row" onClick={() => { void afterClose(() => location.assign('/login')) }}><Plus />프로필 추가</button>
      <button type="button" className="profile-row" onClick={() => { void afterClose(() => setConfirm(true)) }}><LogOut />로그아웃</button>
    </div>
  </div>
  return <>
    {phone ? <Sheet title="프로필 전환" quiet open={open} onOpenChange={change} trigger={trigger}>{content}</Sheet>
      : <Popover.Root open={open} onOpenChange={change}>
        <Popover.Trigger render={trigger} />
        <Popover.Portal><Popover.Positioner side="top" align="start" sideOffset={8} collisionPadding={12} className="z-50">
          <Popover.Popup aria-label="프로필 전환" className="solid-popup bg-popover profile-popover">{content}</Popover.Popup>
        </Popover.Positioner></Popover.Portal>
      </Popover.Root>}
    <Confirm title="로그아웃할까요?" open={confirm} onOpenChange={setConfirm} confirmLabel="로그아웃" onConfirm={() => { void store.logout() }}>
      <p className="text-muted-foreground">{logoutDescription}</p>
    </Confirm>
  </>
}
