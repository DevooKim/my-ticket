import { useCallback, useEffect, useState, type FormEvent } from 'react'
import { Check, Copy, Link2, Mail } from 'lucide-react'
import { api, ApiError } from './api'
import { inviteExpiry, readAccounts, useMe, type Account, type AccountList, type Invite } from './account'
import { copyText } from './clipboard'
import { Button } from './components/ui/button'
import { Confirm } from './confirm'
import { Sheet } from './issue-ui'
import { useNow } from './run-block'
import { AreaHead, Group, RowMenu } from './settings-ui'
import { store, useRows } from './store/hooks'
import { object, rejectionText } from './store/model'

type Shown = { title: string; note: string; url: string }

// The link is in the answer once; the server keeps only its hash, so it cannot be shown again.
function LinkSheet({ shown, onDone }: { shown?: Shown; onDone: () => void }) {
  const [copied, setCopied] = useState(false)
  return <Sheet title={shown?.title ?? ''} open={shown !== undefined} onOpenChange={open => { if (!open) { setCopied(false); onDone() } }}>
    {shown && <div className="grid gap-3">
      <p className="text-muted-foreground">{shown.note}</p>
      <code className="secret-value" aria-label="링크">{shown.url}</code>
      <div className="flex justify-end gap-2">
        <Button type="button" variant="outline" className="mobile-control" onClick={async () => {
          if (await copyText(shown.url)) setCopied(true)
        }}>{copied ? <Check /> : <Copy />}{copied ? '복사됨' : '링크 복사'}</Button>
        <Button type="button" className="mobile-control" onClick={() => { setCopied(false); onDone() }}>완료</Button>
      </div>
    </div>}
  </Sheet>
}

function linkUrl(data: unknown): string {
  if (!object(data) || typeof data.url !== 'string') throw new Error('Invalid link')
  return `${location.origin}${data.url}`
}

function failure(error: unknown) {
  store.notify(error instanceof ApiError && error.reason ? rejectionText(error.reason) : '서버가 거절했습니다')
}

function AccountRow({ account, me, reload, show }: { account: Account; me: boolean; reload: () => void; show: (shown: Shown) => void }) {
  const [confirm, setConfirm] = useState(false)
  const actor = useRows('actors').find(item => item.id === account.id)
  const name = typeof actor?.name === 'string' ? actor.name : account.name
  async function resetLink() {
    try {
      show({
        title: `${account.login ?? name} 비밀번호 재설정 링크`, note: '1일 동안 한 번만 쓸 수 있습니다. 지금만 볼 수 있습니다. 복사해 두세요.',
        url: linkUrl(await api('POST', `/api/accounts/${encodeURIComponent(account.id)}/reset-link`)),
      })
    } catch (error) {
      failure(error)
    }
  }
  async function setDisabled(disabled: boolean) {
    try {
      await api('POST', `/api/accounts/${encodeURIComponent(account.id)}/${disabled ? 'disable' : 'enable'}`)
      reload()
    } catch (error) {
      failure(error)
    }
  }
  return <div className="set-row">
    <span className="actor-tag rounded-full account-mark">{name.slice(0, 1)}</span>
    <div className="set-grow">
      <span className="truncate">{name}{me && <span className="text-muted-foreground"> (나)</span>}</span>
      {account.login && <span className="set-sub font-mono">{account.login}</span>}
    </div>
    {account.admin ? <span className="set-value">관리자</span> : account.disabled && <span className="set-value">사용 중지됨</span>}
    {/* The admin's own row has no menu: the admin cannot be disabled. */}
    {me ? <span className="set-menu-slot" aria-hidden="true" /> : <RowMenu label="계정 메뉴" items={[
      { label: '비밀번호 재설정 링크', onSelect: () => void resetLink() },
      account.disabled
        ? { label: '사용 재개', onSelect: () => void setDisabled(false) }
        : { label: '사용 중지', destructive: true, onSelect: () => setConfirm(true) },
    ]} />}
    <Confirm title="계정을 사용 중지할까요?" confirmLabel="사용 중지" open={confirm} onOpenChange={setConfirm} onConfirm={() => void setDisabled(true)}>
      <p className="text-muted-foreground">{name} · 로그인, API 토큰, 러너가 모두 막힙니다. 데이터는 남습니다.</p>
    </Confirm>
  </div>
}

function InviteRow({ invite, now, reload }: { invite: Invite; now: number; reload: () => void }) {
  async function cancel() {
    try {
      await api('DELETE', `/api/accounts/invites/${encodeURIComponent(invite.id)}`)
      reload()
    } catch (error) {
      failure(error)
    }
  }
  return <div className="set-row">
    <span className="actor-tag rounded-full account-mark"><Mail aria-hidden="true" /></span>
    <div className="set-grow"><span>초대 대기</span><span className="set-sub">{inviteExpiry(invite.expires_at, now)}</span></div>
    <RowMenu label="초대 메뉴" items={[{ label: '초대 취소', destructive: true, onSelect: () => void cancel() }]} />
  </div>
}

// Settings > 계정 관리, for the admin only (SPEC §10.2). Accounts are not synced rows, so it asks the server.
export function AccountsSettings() {
  const me = useMe()
  const now = useNow()
  const [list, setList] = useState<AccountList>()
  const [loadedAt, setLoadedAt] = useState(0)
  const [failed, setFailed] = useState(false)
  const [version, setVersion] = useState(0)
  const [shown, setShown] = useState<Shown>()
  const [busy, setBusy] = useState(false)
  const reload = useCallback(() => setVersion(value => value + 1), [])
  useEffect(() => {
    let current = true
    api('GET', '/api/accounts').then(data => {
      if (!current) return
      // The ticking clock may lag a link made a moment ago; it should read 6 days, not 7.
      setLoadedAt(Date.now())
      setList(readAccounts(data))
      setFailed(false)
    }).catch(() => { if (current) setFailed(true) })
    return () => { current = false }
  }, [version])
  async function invite(event: FormEvent) {
    event.preventDefault()
    setBusy(true)
    try {
      setShown({ title: '초대 링크', note: '7일 동안 한 번만 쓸 수 있습니다. 지금만 볼 수 있습니다. 복사해 두세요.', url: linkUrl(await api('POST', '/api/accounts/invites')) })
      reload()
    } catch (error) {
      failure(error)
    }
    setBusy(false)
  }
  return <div className="settings-stack">
    <AreaHead title="계정 관리">
      <Button type="button" className="mobile-control" disabled={busy} onClick={invite}><Link2 />초대 링크 만들기</Button>
    </AreaHead>
    <Group>
      {list?.accounts.map(account => <AccountRow key={account.id} account={account} me={account.id === me?.id} reload={reload} show={setShown} />)}
      {list?.invites.map(item => <InviteRow key={item.id} invite={item} now={Math.max(now, loadedAt)} reload={reload} />)}
      {!list && !failed && <p className="set-row text-muted-foreground">불러오는 중</p>}
      {failed && <p role="alert" className="set-row text-destructive">계정을 불러오지 못했습니다</p>}
    </Group>
    <LinkSheet shown={shown} onDone={() => setShown(undefined)} />
  </div>
}
