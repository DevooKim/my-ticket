import { useEffect, useRef, useState, type FormEvent } from 'react'
import { useNavigate, useRouter } from '@tanstack/react-router'
import { goBack } from './nav-back'
import { Menu } from '@base-ui/react/menu'
import { ChevronLeft, Copy, Ellipsis } from 'lucide-react'
import { byRegistration, runnersFor } from './bot-runners'
import { botCopy, botCreate, botPatch, botValues, runModes, trimmed, type BotValues } from './bot-values'
import { Button } from './components/ui/button'
import { Confirm } from './confirm'
import { usePhone } from './issue-ui'
import { ChoiceField, showsEffort, useADEChoices } from './model-fields'
import { adeName, adeNames, isOpenRun, leftToAssigner, runnerADEs } from './runs'
import { useAfterSheets } from './sheet-history'
import { store, useRows } from './store/hooks'
import { uuid7, type Row } from './store/model'

type BotList = '/bots' | '/settings/bots'

// The ADEs the bot's runner reported; before it has connected the known names stand in so a bot can be prepared.
function adeOptions(runners: readonly Row[], runner: string, current: string | undefined): string[] {
  const reported = new Set(runnersFor(runners, runner).flatMap(runnerADEs))
  const names = reported.size ? [...reported] : Object.keys(adeNames)
  if (current && !names.includes(current)) names.push(current)
  return names
}

const roles = [
  ['worker', '워커', '맡은 이슈를 직접 작업합니다.'],
  ['orchestrator', '오케스트레이터', '이슈를 하위 이슈로 나눠 다른 봇에 맡깁니다.'],
] as const
const scopes = [
  ['commit', '커밋까지', '구현과 커밋까지 합니다. 나머지는 러너가 합니다.'],
  ['deploy', '배포까지', '테스트, 머지, 배포를 봇이 직접 합니다. GitHub PR은 봇이 열고 러너가 머지합니다.'],
] as const

function Choose({ label, options, value, onChange }: {
  label: string; options: readonly (readonly [string, string, string])[]; value: string; onChange: (value: string) => void
}) {
  return <div className="bot-choice">
    <span>{label}</span>
    <div className="segmented" role="group" aria-label={label}>
      {options.map(([id, text]) => <button key={id} type="button" aria-pressed={value === id} onClick={() => onChange(id)}>{text}</button>)}
    </div>
    <p className="bot-hint">{options.find(([id]) => id === value)?.[2]}</p>
  </div>
}

// What the person typed over the saved values. Fields left alone keep following the row, so a change made on another device shows up.
function useDraft(saved: BotValues, onEdit?: () => void) {
  const [draft, setDraft] = useState<Partial<BotValues>>({})
  const merged = { ...saved, ...draft }
  const choices = useADEChoices(merged.ade, merged.runner)
  const values: BotValues = { ...merged, effort: showsEffort(choices, merged.model) ? merged.effort : '' }
  return {
    values,
    set: (change: Partial<BotValues>) => { setDraft(previous => ({ ...previous, ...change })); onEdit?.() },
    reset: () => setDraft({}),
  }
}

// The bot runs on this runner (SPEC §3); with one runner there is nothing to pick. Another runner keeps the ADE only if it has it.
function RunnerField({ values, runners, set, locked }: {
  values: BotValues; runners: readonly Row[]; set: (change: Partial<BotValues>) => void; locked?: boolean
}) {
  if (runners.length < 2) return null
  function pick(runner: string) {
    const ades = adeOptions(runners, runner, undefined)
    set({ runner, ...(!ades.includes(values.ade) && { ade: ades[0] ?? '', model: '', effort: '', mode: '' }) })
  }
  return <label>러너<select className="field" name="runner" value={values.runner} disabled={locked} onChange={event => pick(event.target.value)}>
    {byRegistration(runners).map(runner => <option key={String(runner.id)} value={String(runner.id)}>{String(runner.name)}</option>)}
  </select>{locked && <span className="bot-hint">실행이 끝나지 않은 봇은 러너를 바꿀 수 없습니다</span>}</label>
}

function BotFields({ values, ades, set, nameRef, focus, runners, locked }: {
  values: BotValues; ades: readonly string[]; set: (change: Partial<BotValues>) => void; nameRef?: React.Ref<HTMLInputElement>; focus?: boolean
  runners: readonly Row[]; locked?: boolean
}) {
  const choices = useADEChoices(values.ade, values.runner)
  const modes = runModes[values.ade] ?? []
  return <>
    <label>이름<input ref={nameRef} className="field font-mono" name="name" value={values.name} onChange={event => set({ name: event.target.value })} autoComplete="off" autoFocus={focus} required /></label>
    <RunnerField values={values} runners={runners} set={set} locked={locked} />
    <label>ADE<select className="field" name="ade" value={values.ade} onChange={event => set({ ade: event.target.value, model: '', effort: '', mode: '' })}>
      {ades.map(name => <option key={name} value={name}>{adeName(name)}</option>)}
    </select></label>
    <label>모델<ChoiceField kind="model" ade={values.ade} runner={values.runner} value={values.model} boxed empty={leftToAssigner} onChange={model => set({ model })} /></label>
    {showsEffort(choices, values.model) && <label>Effort<ChoiceField kind="effort" ade={values.ade} runner={values.runner} model={values.model} value={values.effort} boxed empty={leftToAssigner} onChange={effort => set({ effort })} /></label>}
    {modes.length > 0 && <label>실행 모드<select className="field" name="mode" value={values.mode} onChange={event => set({ mode: event.target.value })}>
      <option value="">기본</option>
      {modes.map(([name, label]) => <option key={name} value={name}>{label}</option>)}
    </select></label>}
    <Choose label="역할" options={roles} value={values.role} onChange={role => set({ role })} />
    <Choose label="범위" options={scopes} value={values.scope} onChange={scope => set({ scope })} />
    <label className="bot-form-wide">지시문<textarea className="field detail-text" name="instructions" rows={4} value={values.instructions} onChange={event => set({ instructions: event.target.value })} /></label>
  </>
}

function Nav({ list, children }: { list: BotList; children?: React.ReactNode }) {
  const phone = usePhone()
  const router = useRouter()
  const headerBack = list === '/bots' && phone
  if (headerBack && !children) return null
  return <nav className="detail-nav">
    {!headerBack && <button type="button" className="detail-back" onClick={() => goBack(router, list)}><ChevronLeft />봇</button>}
    {children}
  </nav>
}

function MoreMenu({ botId, list }: { botId: string; list: BotList }) {
  const navigate = useNavigate()
  return <Menu.Root>
    <Menu.Trigger render={<Button variant="ghost" size="icon" className="bot-more mobile-control" aria-label="더 보기" />}><Ellipsis /></Menu.Trigger>
    <Menu.Portal>
      <Menu.Positioner align="end" sideOffset={8} collisionPadding={12} className="z-50">
        <Menu.Popup className="solid-popup bg-popover menu-popup">
          <Menu.Item className="menu-item" onClick={() => { void navigate({ to: `${list}/new`, search: { from: botId } }) }}><Copy />복제</Menu.Item>
        </Menu.Popup>
      </Menu.Positioner>
    </Menu.Portal>
  </Menu.Root>
}

function EditBot({ bot, actor, actors, list }: { bot: Row; actor: Row; actors: readonly Row[]; list: BotList }) {
  const botId = String(bot.actor_id)
  const runners = useRows('runners')
  // Its open run finishes in a worktree on this runner, so the bot stays until that run ends.
  const busyRun = useRows('runs').some(run => run.bot_id === botId && isOpenRun(run))
  const navigate = useNavigate()
  const afterSheets = useAfterSheets()
  const [error, setError] = useState<string>()
  const [saved, setSaved] = useState(false)
  const [busy, setBusy] = useState(false)
  const stored = botValues(bot, String(actor.name))
  const { values, set, reset } = useDraft(stored, () => { setSaved(false); setError(undefined) })
  const patch = botPatch(stored, trimmed(values))
  const dirty = Object.keys(patch).length > 0
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!dirty || busy) return
    const name = values.name.trim()
    if (actors.some(item => item.id !== botId && String(item.name).toLowerCase() === name.toLowerCase())) {
      setError('이미 있는 이름')
      return
    }
    setBusy(true)
    const ok = await store.request('bot.update', { id: botId, patch })
    setBusy(false)
    if (ok) { reset(); setSaved(true) }
  }
  return <div className="settings-stack">
    <Nav list={list}><MoreMenu botId={botId} list={list} /></Nav>
    <form onSubmit={submit} className="glass-panel settings-section bot-form">
      <div className="bot-form-wide bot-head">
        <h2 className="font-mono">{String(actor.name)}</h2>
        <p className="bot-hint">켜고 끄기는 봇 목록의 스위치로 합니다.</p>
      </div>
      <BotFields values={values} ades={adeOptions(runners, values.runner, String(bot.ade))} set={set} runners={runners} locked={busyRun && values.runner === stored.runner} />
      {error && <p role="alert" className="bot-form-wide text-destructive">{error}</p>}
      <div className="bot-form-wide bot-actions">
        <Button type="submit" size="lg" className="mobile-control" disabled={!dirty || busy}>저장</Button>
        {saved && !dirty && <span role="status" className="text-faint">저장됨</span>}
      </div>
    </form>
    <section className="glass-panel settings-section">
      <Confirm title="봇을 삭제할까요?" confirmLabel="삭제"
        onConfirm={async () => {
          // Leave before deleting, as the issue page does, so the removed bot never shows as missing.
          await afterSheets()
          await navigate({ to: list, replace: true })
          void store.request('bot.delete', { id: botId })
        }}
        trigger={<Button type="button" variant="destructive" size="lg" className="mobile-control justify-self-start">봇 삭제</Button>}>
        <p className="text-muted-foreground"><span className="font-mono">{String(actor.name)}</span> · 이 봇의 실행은 취소되고, 끝나지 않은 이슈의 담당자는 나로 바뀝니다</p>
      </Confirm>
    </section>
  </div>
}

export function BotPage({ botId, list }: { botId: string; list: BotList }) {
  const bots = useRows('bots')
  const actors = useRows('actors')
  const bot = bots.find(item => item.actor_id === botId)
  const actor = actors.find(item => item.id === botId)
  if (!bot || !actor) return <div className="settings-stack"><Nav list={list} /><p className="text-muted-foreground">대상을 찾을 수 없습니다</p></div>
  return <EditBot key={botId} bot={bot} actor={actor} actors={actors} list={list} />
}

export function NewBotPage({ from, list }: { from?: string; list: BotList }) {
  const bots = useRows('bots')
  const actors = useRows('actors')
  const runners = useRows('runners')
  const navigate = useNavigate()
  const nameRef = useRef<HTMLInputElement>(null)
  const [error, setError] = useState<string>()
  const [busy, setBusy] = useState(false)
  const source = bots.find(item => item.actor_id === from)
  const sourceName = String(actors.find(item => item.id === from)?.name ?? '')
  const firstRunner = String(byRegistration(runners)[0]?.id ?? '')
  const initial: BotValues = source ? botCopy(source, sourceName, actors.map(item => String(item.name)))
    : { name: '', runner: firstRunner, ade: adeOptions(runners, firstRunner, undefined)[0] ?? '', model: '', effort: '', mode: '', role: 'worker', scope: 'commit', instructions: '' }
  const { values, set } = useDraft(initial, () => setError(undefined))
  const ades = adeOptions(runners, values.runner, source ? String(source.ade) : undefined)
  // The copy's name is a guess, so it starts selected and typing replaces it.
  useEffect(() => { if (from) nameRef.current?.select() }, [from])
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const name = values.name.trim()
    if (!name || busy) return
    if (actors.some(item => String(item.name).toLowerCase() === name.toLowerCase())) {
      setError('이미 있는 이름')
      return
    }
    setBusy(true)
    const id = uuid7()
    const ok = await store.request('bot.create', botCreate(id, values))
    setBusy(false)
    if (ok) void navigate({ to: `${list}/$botId`, params: { botId: id }, replace: true })
  }
  return <div className="settings-stack">
    <Nav list={list} />
    <form onSubmit={submit} className="glass-panel settings-section bot-form">
      <h2 className="bot-form-wide">새 봇</h2>
      <BotFields values={values} ades={ades} set={set} nameRef={nameRef} focus runners={runners} />
      {error && <p role="alert" className="bot-form-wide text-destructive">{error}</p>}
      <div className="bot-form-wide bot-actions">
        <Button type="submit" size="lg" className="mobile-control" disabled={busy}>봇 만들기</Button>
      </div>
    </form>
  </div>
}
