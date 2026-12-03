import { useCallback, useEffect, useState, type FormEvent } from 'react'
import { Check, Copy } from 'lucide-react'
import { api } from './api'
import { copyText } from './clipboard'
import { Button } from './components/ui/button'
import { Confirm } from './confirm'
import { ActorName } from './issue-ui'
import { DetectButton, RunnerModels } from './model-fields'
import { toolName } from './run-marks'
import { adeName, runnerADEs, runnerConnected } from './runs'
import { useNow } from './run-block'
import { store, useRows } from './store/hooks'
import { object } from './store/model'
import { uuid7Time } from './store/run-events'
import { stamp } from './timeline'

function CopyField({ label, value }: { label: string; value: string }) {
  const [copied, setCopied] = useState(false)
  return <div className="secret-row">
    <code className="secret-value" aria-label={label}>{value}</code>
    <Button type="button" variant="outline" size="icon-lg" className="mobile-control" aria-label={`${label} 복사`} onClick={async () => {
      if (await copyText(value)) {
        setCopied(true)
        setTimeout(() => setCopied(false), 2000)
      }
    }}>{copied ? <Check /> : <Copy />}</Button>
  </div>
}

// The token only exists in this response; closing the panel drops it for good.
function Secret({ token, command, onClose }: { token: string; command: string; onClose: () => void }) {
  return <div className="secret-once" role="status">
    <p>지금만 볼 수 있습니다. 복사해 두세요.</p>
    <CopyField label="토큰" value={token} />
    <CopyField label="명령" value={command} />
    <Button type="button" variant="outline" size="lg" className="mobile-control justify-self-start" onClick={onClose}>닫기</Button>
  </div>
}

function readCreated(data: unknown): { id: string; token: string } | undefined {
  return object(data) && typeof data.id === 'string' && typeof data.token === 'string' ? { id: data.id, token: data.token } : undefined
}

export function RunnerSettings() {
  const runners = useRows('runners')
  const now = useNow()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState(false)
  const [created, setCreated] = useState<{ token: string; name: string }>()
  async function create(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const form = event.currentTarget
    const name = String(new FormData(form).get('name') ?? '').trim()
    if (!name || busy) return
    setBusy(true)
    setError(false)
    try {
      const result = readCreated(await api('POST', '/api/runners', { name }))
      if (!result) throw new Error('Invalid runner')
      setCreated({ token: result.token, name })
      form.reset()
    } catch {
      setError(true)
    }
    setBusy(false)
  }
  async function remove(id: string) {
    try {
      await api('DELETE', `/api/runners/${encodeURIComponent(id)}`)
    } catch {
      store.notify('러너 삭제')
    }
  }
  return <section id="runners" className="glass-panel settings-section">
    <h2>러너</h2>
    <div className="grid">{runners.map(runner => {
      const on = runnerConnected(runner, now)
      const ades = runnerADEs(runner)
      return <div key={String(runner.id)} className="settings-row">
        <span className="led" data-on={on || undefined} aria-hidden="true" />
        <div className="min-w-0">
          <div className="flex flex-wrap items-center gap-x-3"><span className="font-medium">{String(runner.name)}</span><span className="text-faint">{on ? '연결됨' : '러너 연결 끊김'}</span></div>
          <div className="bots-spec">{[runner.tool ? toolName(runner.tool) : '', ades.map(adeName).join(', ')].filter(Boolean).join(' · ') || '아직 연결되지 않음'}</div>
          <RunnerModels runner={runner} now={now} />
        </div>
        {on && <DetectButton runnerId={String(runner.id)} />}
        <Confirm title="러너를 삭제할까요?" confirmLabel="삭제" onConfirm={() => void remove(String(runner.id))}
          trigger={<Button type="button" variant="ghost" className="mobile-control">삭제</Button>}>
          <p className="text-muted-foreground"><span className="font-medium">{String(runner.name)}</span> · 이 러너에서 진행 중인 실행은 실패로 끝납니다</p>
        </Confirm>
      </div>
    })}
    {!runners.length && <p className="text-muted-foreground">러너 없음</p>}</div>
    <form onSubmit={create} className="settings-form">
      <label>이름<input className="field" name="name" autoComplete="off" required /></label>
      <Button type="submit" size="lg" className="mobile-control" disabled={busy}>러너 만들기</Button>
    </form>
    {error && <p role="alert" className="text-destructive">러너를 만들지 못했습니다</p>}
    {created && <Secret token={created.token} command={`mt runner register --url ${location.origin} --token ${created.token} --name ${created.name}`} onClose={() => setCreated(undefined)} />}
  </section>
}

type Token = { id: string; actor_id: string }

function readTokens(data: unknown): Token[] {
  if (!Array.isArray(data)) throw new Error('Invalid tokens')
  return data.filter(object).map(item => ({ id: String(item.id), actor_id: String(item.actor_id) }))
}

export function TokenSettings() {
  const actors = useRows('actors')
  const [tokens, setTokens] = useState<Token[]>()
  const [failed, setFailed] = useState(false)
  const [version, setVersion] = useState(0)
  const [busy, setBusy] = useState(false)
  const [created, setCreated] = useState<string>()
  const reload = useCallback(() => setVersion(value => value + 1), [])
  useEffect(() => {
    let current = true
    api('GET', '/api/tokens').then(data => {
      if (!current) return
      setTokens(readTokens(data))
      setFailed(false)
    }).catch(() => { if (current) setFailed(true) })
    return () => { current = false }
  }, [version])
  const actorMap = new Map(actors.map(actor => [String(actor.id), actor]))
  const human = actors.find(actor => actor.kind === 'human')
  async function create(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const actor = String(new FormData(event.currentTarget).get('actor') ?? human?.id ?? '')
    if (!actor || busy) return
    setBusy(true)
    setFailed(false)
    try {
      const result = readCreated(await api('POST', '/api/tokens', { actor_id: actor }))
      if (!result) throw new Error('Invalid token')
      setCreated(result.token)
      reload()
    } catch {
      setFailed(true)
    }
    setBusy(false)
  }
  async function remove(id: string) {
    try {
      await api('DELETE', `/api/tokens/${encodeURIComponent(id)}`)
      reload()
    } catch {
      store.notify('토큰 삭제')
    }
  }
  return <section id="tokens" className="glass-panel settings-section">
    <h2>API 토큰</h2>
    <div className="grid">{tokens?.map(token => {
      const actor = actorMap.get(token.actor_id)
      const at = uuid7Time(token.id)
      return <div key={token.id} className="settings-row">
        <span />
        <div className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1">{actor ? <ActorName actor={actor} badge /> : <span className="text-faint">{token.actor_id}</span>}{at && <time className="issue-key" dateTime={at}>{stamp(at)}</time>}</div>
        <Confirm title="토큰을 삭제할까요?" confirmLabel="삭제" onConfirm={() => void remove(token.id)}
          trigger={<Button type="button" variant="ghost" className="mobile-control">삭제</Button>}>
          <p className="text-muted-foreground">이 토큰을 쓰는 곳은 더 이상 접속할 수 없습니다</p>
        </Confirm>
      </div>
    })}
    {tokens && !tokens.length && <p className="text-muted-foreground">토큰 없음</p>}
    {!tokens && !failed && <p className="text-muted-foreground">불러오는 중</p>}</div>
    {failed && <p role="alert" className="text-destructive">토큰을 불러오거나 만들지 못했습니다</p>}
    <form onSubmit={create} className="settings-form">
      <label>대상<select className="field" name="actor" defaultValue={String(human?.id ?? '')}>
        {actors.map(actor => <option key={String(actor.id)} value={String(actor.id)}>{String(actor.name)}</option>)}
      </select></label>
      <Button type="submit" size="lg" className="mobile-control" disabled={busy || !actors.length}>토큰 만들기</Button>
    </form>
    {created && <Secret token={created} command={`mt login --url ${location.origin} --token ${created}`} onClose={() => setCreated(undefined)} />}
  </section>
}
