import { Fragment, useCallback, useEffect, useState, type FormEvent } from 'react'
import { Link } from '@tanstack/react-router'
import { Check, Copy, Minus, Plus } from 'lucide-react'
import { api } from './api'
import { useMe } from './account'
import { isBotOn } from './bot-runners'
import { copyText } from './clipboard'
import { Button } from './components/ui/button'
import { Confirm } from './confirm'
import { ActorName, Sheet } from './issue-ui'
import { DetectButton } from './model-fields'
import { runnerCatalogs } from './models'
import { adeName, maxRunning, runnerState } from './runs'
import { useNow } from './run-block'
import { AreaHead, Group, RowMenu, monthDay, useSettingsData, type Token, type TokenList } from './settings-ui'
import { runnerLine, updateNeeded } from './settings-steps'
import { store, useMySettings, useRows } from './store/hooks'
import { object, type Row } from './store/model'
import { uuid7Time } from './store/run-events'
import { useServerVersion } from './version'

export function CopyField({ label, value }: { label: string; value: string }) {
  const [copied, setCopied] = useState(false)
  return <div className="secret-row">
    <code className="secret-value" aria-label={label}>{value}</code>
    <Button type="button" variant="outline" className="mobile-control" aria-label={`${label} 복사`} onClick={async () => {
      if (await copyText(value)) {
        setCopied(true)
        setTimeout(() => setCopied(false), 2000)
      }
    }}>{copied ? <Check /> : <Copy />}복사</Button>
  </div>
}

function readCreated(data: unknown): { id: string; token: string } | undefined {
  return object(data) && typeof data.id === 'string' && typeof data.token === 'string' ? { id: data.id, token: data.token } : undefined
}

// Saved at once: the −/+ is the only way to change it, so there is nothing to undo before a save.
function Concurrency() {
  const current = maxRunning(useMySettings())
  const set = (value: number) => { void store.request('setting.set', { key: 'max_running', value }) }
  return <div className="set-row">
    <div className="set-grow"><span>동시 실행</span><span className="set-sub">한 번에 실행하는 봇 수</span></div>
    <span className="stepper" role="group" aria-label="동시 실행">
      <Button type="button" variant="ghost" size="icon" className="mobile-control" aria-label="줄이기" disabled={current <= 1} onClick={() => set(current - 1)}><Minus /></Button>
      <output className="font-mono" aria-live="polite">{current}</output>
      <Button type="button" variant="ghost" size="icon" className="mobile-control" aria-label="늘리기" disabled={current >= 99} onClick={() => set(current + 1)}><Plus /></Button>
    </span>
  </div>
}

function RunnerRow({ runner, now }: { runner: Row; now: number }) {
  const [confirm, setConfirm] = useState(false)
  const actors = useRows('actors')
  // Its bots run nowhere else, so deleting the runner deletes them too (SPEC §3).
  const bots = useRows('bots').filter(bot => isBotOn(bot, runner))
  const botActors = actors.filter(actor => bots.some(bot => bot.actor_id === actor.id)).sort((a, b) => String(a.name).localeCompare(String(b.name)))
  const state = runnerState(runner, now)
  const serverVersion = useServerVersion()
  const failures = runnerCatalogs(runner).filter(catalog => catalog.error).map(catalog => `${adeName(catalog.ade)}: ${catalog.error}`).join('\n')
  async function remove() {
    try {
      await api('DELETE', `/api/runners/${encodeURIComponent(String(runner.id))}`)
    } catch {
      store.notify('러너 삭제')
    }
  }
  return <div className="set-row">
    <span className="led" data-on={state === 'connected' || undefined} data-state={state} aria-hidden="true" />
    <div className="set-grow">
      <span className="truncate">{String(runner.name)}</span>
      <span className="set-sub" title={failures || undefined}>{runnerLine(runner, now, serverVersion).split(' · ').map((part, index) => <Fragment key={index}>{index > 0 && ' · '}{part === updateNeeded ? <span className="set-sub" data-failed="">{part}</span> : part}</Fragment>)}</span>
      <span className="runner-bots">{botActors.length ? botActors.map(actor => <Link key={String(actor.id)} to="/settings/bots/$botId" params={{ botId: String(actor.id) }}><ActorName actor={actor} badge /></Link>)
        : <span className="set-sub">봇 없음</span>}</span>
    </div>
    {state === 'connected' && <DetectButton runnerId={String(runner.id)}>모델 다시 감지</DetectButton>}
    <RowMenu label={`${String(runner.name)} 메뉴`} items={[{ label: '삭제', destructive: true, onSelect: () => setConfirm(true) }]} />
    <Confirm title="러너를 삭제할까요?" confirmLabel="삭제" open={confirm} onOpenChange={setConfirm} onConfirm={() => void remove()}>
      <p className="text-muted-foreground"><span className="font-medium">{String(runner.name)}</span> · {bots.length > 0
        ? `이 러너의 봇 ${bots.length}개도 삭제되고 그 봇의 실행은 취소되며, 끝나지 않은 이슈의 담당자는 나로 바뀝니다`
        : '이 러너에서 진행 중인 실행은 실패로 끝납니다'}</p>
    </Confirm>
  </div>
}

// The connect steps open in place; the new runner's line turns to 연결됨 here once it reports in.
function AddRunner({ onDone }: { onDone: () => void }) {
  const runners = useRows('runners')
  const now = useNow()
  const [name, setName] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState(false)
  const [created, setCreated] = useState<{ id: string; token: string; name: string }>()
  async function create(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const value = name.trim()
    if (!value || busy) return
    setBusy(true)
    setError(false)
    try {
      const result = readCreated(await api('POST', '/api/runners', { name: value }))
      if (!result) throw new Error('Invalid runner')
      setCreated({ ...result, name: value })
    } catch {
      setError(true)
    }
    setBusy(false)
  }
  if (!created) return <form className="glass-panel set-card set-callout" onSubmit={create}>
    <div className="set-card-head"><h3>러너 추가</h3></div>
    <div className="set-row set-wrap">
      <label className="set-field set-grow">이름<input className="field" value={name} onChange={event => setName(event.target.value)} autoComplete="off" autoFocus /></label>
      <div className="flex gap-2 self-end">
        <Button type="button" variant="outline" className="mobile-control" onClick={onDone}>취소</Button>
        <Button type="submit" className="mobile-control" disabled={busy || !name.trim()}>러너 만들기</Button>
      </div>
    </div>
    {error && <p role="alert" className="set-row text-destructive">러너를 만들지 못했습니다</p>}
  </form>
  const runner = runners.find(item => item.id === created.id)
  const connected = runner !== undefined && runnerState(runner, now) === 'connected'
  return <section className="glass-panel set-card set-callout" aria-label={`${created.name} 연결`}>
    <div className="set-card-head"><h3>{created.name} 연결</h3></div>
    <div className="set-row"><span className="set-step">1</span><div className="set-grow"><span>그 기기에 mt 설치</span><span className="set-sub">이미 있으면 건너뜁니다.</span></div></div>
    <div className="set-row"><span className="set-step">2</span><CopyField label="등록 명령" value={`mt runner register --url ${location.origin} --token ${created.token} --name ${JSON.stringify(created.name)}`} /></div>
    <div className="set-row"><span className="set-step">3</span><CopyField label="시작 명령" value="mt runner install" /></div>
    <div className="set-row" role="status">
      <span className="led" data-on={connected || undefined} data-state={connected ? 'connected' : 'waiting'} aria-hidden="true" />
      <span className="set-grow set-sub">{connected ? '연결됨' : '연결을 기다리는 중입니다. 연결되면 이 줄이 바뀝니다. 토큰은 이 창을 닫으면 다시 볼 수 없습니다.'}</span>
      <Button type="button" variant={connected ? 'default' : 'outline'} className="mobile-control" onClick={onDone}>완료</Button>
    </div>
  </section>
}

export function RunnerSettings() {
  const runners = useRows('runners')
  const now = useNow()
  const [adding, setAdding] = useState(false)
  return <div className="settings-stack">
    <AreaHead title="러너">{!adding && <Button type="button" className="mobile-control" onClick={() => setAdding(true)}><Plus />러너 추가</Button>}</AreaHead>
    {adding && <AddRunner onDone={() => setAdding(false)} />}
    <Group>
      {runners.map(runner => <RunnerRow key={String(runner.id)} runner={runner} now={now} />)}
      {!runners.length && <p className="set-row text-muted-foreground">러너 없음</p>}
      <Concurrency />
    </Group>
  </div>
}

function readTokens(data: unknown): Token[] {
  if (!Array.isArray(data)) throw new Error('Invalid tokens')
  return data.filter(object).map(item => ({
    id: String(item.id),
    actor_id: String(item.actor_id),
    scope: item.scope === 'mcp' || item.scope === 'mcp:read' ? item.scope : undefined,
    client_name: typeof item.client_name === 'string' ? item.client_name : undefined,
  }))
}

// Tokens are not synced rows (SPEC §6.1), so the settings frame asks the server once and again after a change.
export function useTokenList(): TokenList {
  const [tokens, setTokens] = useState<Token[]>()
  const [failed, setFailed] = useState(false)
  const [version, setVersion] = useState(0)
  const reloadTokens = useCallback(() => setVersion(value => value + 1), [])
  useEffect(() => {
    let current = true
    api('GET', '/api/tokens').then(data => {
      if (!current) return
      setTokens(readTokens(data))
      setFailed(false)
    }).catch(() => { if (current) setFailed(true) })
    return () => { current = false }
  }, [version])
  return { tokens, tokensFailed: failed, reloadTokens }
}

function CreateToken() {
  const actors = useRows('actors')
  const { reloadTokens } = useSettingsData()
  // Other people's rows may be synced too; tokens are for this account and its bots.
  const meId = useMe()?.id
  const human = actors.find(actor => actor.id === meId) ?? actors.find(actor => actor.kind === 'human')
  const [open, setOpen] = useState(false)
  const [actor, setActor] = useState('')
  const [busy, setBusy] = useState(false)
  const [failed, setFailed] = useState(false)
  const [created, setCreated] = useState<string>()
  const change = (next: boolean) => {
    setOpen(next)
    if (!next) { setCreated(undefined); setFailed(false); setActor('') }
  }
  async function create(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const target = actor || String(human?.id ?? '')
    if (!target || busy) return
    setBusy(true)
    setFailed(false)
    try {
      const result = readCreated(await api('POST', '/api/tokens', { actor_id: target }))
      if (!result) throw new Error('Invalid token')
      setCreated(result.token)
      reloadTokens()
    } catch {
      setFailed(true)
    }
    setBusy(false)
  }
  return <Sheet title="토큰 만들기" open={open} onOpenChange={change}
    trigger={<Button type="button" variant="outline" className="mobile-control"><Plus />토큰 만들기</Button>}>
    {created ? <div className="grid gap-3">
      <p className="text-muted-foreground">지금만 볼 수 있습니다. 복사해 두세요.</p>
      <CopyField label="토큰" value={created} />
      <CopyField label="명령" value={`mt login --url ${location.origin} --token ${created}`} />
      <Button type="button" className="mobile-control justify-self-end" onClick={() => change(false)}>완료</Button>
    </div> : <form onSubmit={create} className="grid gap-3">
      <label className="set-field">대상<select className="field" value={actor || String(human?.id ?? '')} onChange={event => setActor(event.target.value)}>
        {actors.map(item => <option key={String(item.id)} value={String(item.id)}>{String(item.name)}</option>)}
      </select></label>
      {failed && <p role="alert" className="text-destructive">토큰을 만들지 못했습니다</p>}
      <div className="flex justify-end gap-2">
        <Button type="button" variant="outline" className="mobile-control" onClick={() => change(false)}>취소</Button>
        <Button type="submit" className="mobile-control" disabled={busy || !actors.length}>토큰 만들기</Button>
      </div>
    </form>}
  </Sheet>
}

function TokenRow({ token, actor }: { token: Token; actor?: Row }) {
  const { reloadTokens } = useSettingsData()
  const [confirm, setConfirm] = useState(false)
  const at = uuid7Time(token.id)
  const purpose = token.scope
    ? ['MCP', token.client_name, token.scope === 'mcp:read' && '읽기 전용']
    : [actor?.kind === 'bot' ? '봇으로 동작' : 'mt login 용']
  async function remove() {
    try {
      await api('DELETE', `/api/tokens/${encodeURIComponent(token.id)}`)
      reloadTokens()
    } catch {
      store.notify('토큰 삭제')
    }
  }
  return <div className="set-row">
    <div className="set-grow">
      <span>{actor ? <ActorName actor={actor} badge /> : <span className="text-faint">{token.actor_id}</span>}</span>
      <span className="set-sub">{[...purpose, at ? `${monthDay(at)} 만듦` : ''].filter(Boolean).join(' · ')}</span>
    </div>
    <RowMenu label="토큰 메뉴" items={[{ label: '삭제', destructive: true, onSelect: () => setConfirm(true) }]} />
    <Confirm title="토큰을 삭제할까요?" confirmLabel="삭제" open={confirm} onOpenChange={setConfirm} onConfirm={() => void remove()}>
      <p className="text-muted-foreground">이 토큰을 쓰는 곳은 더 이상 접속할 수 없습니다</p>
    </Confirm>
  </div>
}

export function TokenSettings() {
  const actors = useRows('actors')
  const { tokens, tokensFailed } = useSettingsData()
  const actorMap = new Map(actors.map(actor => [String(actor.id), actor]))
  return <div className="settings-stack">
    <AreaHead title="API 토큰"><CreateToken /></AreaHead>
    <Group>
      {tokens?.map(token => <TokenRow key={token.id} token={token} actor={actorMap.get(token.actor_id)} />)}
      {tokens && !tokens.length && <p className="set-row text-muted-foreground">토큰 없음</p>}
      {!tokens && !tokensFailed && <p className="set-row text-muted-foreground">불러오는 중</p>}
      {tokensFailed && <p role="alert" className="set-row text-destructive">토큰을 불러오지 못했습니다</p>}
    </Group>
  </div>
}
