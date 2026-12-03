import { useState, type FormEvent } from 'react'
import { ChevronRight } from 'lucide-react'
import { Button } from './components/ui/button'
import { Confirm } from './confirm'
import { ChoiceField, MissingBots, showsEffort, useADEChoices } from './model-fields'
import { ActorName } from './issue-ui'
import { adeName, adeNames, botSpec, maxRunning, runnerADEs } from './runs'
import { store, useRows } from './store/hooks'
import { uuid7, type Row } from './store/model'

// The ADEs a runner reported; before any runner has connected the known names stand in so a bot can be prepared.
function adeChoices(runners: readonly Row[], current: string | undefined): string[] {
  const reported = new Set(runners.flatMap(runnerADEs))
  const names = reported.size ? [...reported] : Object.keys(adeNames)
  if (current && !names.includes(current)) names.push(current)
  return names
}

function BotForm({ bot, actor, onDone }: { bot?: Row; actor?: Row; onDone?: () => void }) {
  const runners = useRows('runners')
  const actors = useRows('actors')
  const [error, setError] = useState<string>()
  const [busy, setBusy] = useState(false)
  const ades = adeChoices(runners, bot ? String(bot.ade) : undefined)
  const [ade, setAde] = useState(String(bot?.ade ?? ades[0] ?? ''))
  const [model, setModel] = useState(String(bot?.model ?? ''))
  const [effort, setEffort] = useState(String(bot?.effort ?? ''))
  const choices = useADEChoices(ade)
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const form = event.currentTarget
    const data = new FormData(form)
    const text = (name: string) => String(data.get(name) ?? '').trim()
    const name = text('name')
    if (!name) return
    if (actors.some(item => item.id !== bot?.actor_id && String(item.name).toLowerCase() === name.toLowerCase())) {
      setError('이미 있는 이름')
      return
    }
    setError(undefined)
    const next = {
      name, ade, model: model.trim(), effort: showsEffort(choices, model) ? effort.trim() : '', role: text('role'),
      scope: data.get('deploy') === 'on' ? 'deploy' : 'commit', instructions: String(data.get('instructions') ?? ''),
      enabled: data.get('enabled') === 'on',
    }
    setBusy(true)
    if (bot) {
      const current: Row = { ...bot, name: actor?.name, model: bot.model ?? '', effort: bot.effort ?? '' }
      const patch = Object.fromEntries(Object.entries(next).filter(([key, value]) => value !== current[key])
        .map(([key, value]) => [key, (key === 'model' || key === 'effort') && value === '' ? null : value]))
      if (Object.keys(patch).length) await store.request('bot.update', { id: bot.actor_id, patch })
    } else if (await store.request('bot.create', {
      id: uuid7(), ...next, model: next.model || undefined, effort: next.effort || undefined,
    })) {
      form.reset()
      setAde(ades[0] ?? '')
      setModel('')
      setEffort('')
    }
    setBusy(false)
    onDone?.()
  }
  return <form onSubmit={submit} className="bot-form">
    <label>이름<input className="field font-mono" name="name" defaultValue={String(actor?.name ?? '')} autoComplete="off" required /></label>
    <label>ADE<select className="field" name="ade" value={ade} onChange={event => { setAde(event.target.value); setModel(''); setEffort('') }}>
      {ades.map(name => <option key={name} value={name}>{adeName(name)}</option>)}
    </select></label>
    <label>모델<ChoiceField kind="model" ade={ade} value={model} boxed onChange={value => setModel(value)} /></label>
    {showsEffort(choices, model) && <label>Effort<ChoiceField kind="effort" ade={ade} model={model} value={effort} boxed onChange={value => setEffort(value)} /></label>}
    <label>역할<select className="field" name="role" defaultValue={String(bot?.role ?? 'worker')}>
      <option value="worker">워커</option><option value="orchestrator">오케스트레이터</option>
    </select></label>
    <label className="bot-form-wide">지시문<textarea className="field detail-text" name="instructions" rows={3} defaultValue={String(bot?.instructions ?? '')} /></label>
    <div className="bot-form-checks">
      <label className="check-label"><input type="checkbox" name="deploy" defaultChecked={bot?.scope === 'deploy'} />배포까지 수행</label>
      <label className="check-label"><input type="checkbox" name="enabled" defaultChecked={bot ? bot.enabled !== false : true} />켜짐</label>
    </div>
    {error && <p role="alert" className="bot-form-wide text-destructive">{error}</p>}
    <div className="bot-form-wide flex flex-wrap items-center gap-2">
      <Button type="submit" size="lg" variant={bot ? 'outline' : 'default'} className="mobile-control" disabled={busy}>{bot ? '저장' : '봇 만들기'}</Button>
      {bot && <Confirm title="봇을 삭제할까요?" confirmLabel="삭제" onConfirm={() => { void store.request('bot.delete', { id: bot.actor_id }) }}
        trigger={<Button type="button" size="lg" variant="ghost" className="mobile-control">삭제</Button>}>
        <p className="text-muted-foreground"><span className="font-mono">{String(actor?.name ?? '')}</span> · 이 봇의 실행은 취소됩니다</p>
      </Confirm>}
    </div>
  </form>
}

function BotItem({ bot, actor }: { bot: Row; actor?: Row }) {
  const [open, setOpen] = useState(false)
  // Remount the form when the server row changes so it shows the saved values.
  const version = JSON.stringify([actor?.name, bot.ade, bot.model, bot.effort, bot.role, bot.scope, bot.instructions, bot.enabled])
  return <div className="bot-item">
    <button type="button" className="bot-item-head" aria-expanded={open} onClick={() => setOpen(!open)}>
      <ChevronRight className="run-chevron" />
      <span className="led" data-on={bot.enabled !== false || undefined} role="img" aria-label={bot.enabled === false ? '꺼짐' : '켜짐'} />
      {actor && <ActorName actor={actor} badge />}
      <span className="bots-spec truncate">{botSpec(bot)}</span>
      <span className="ml-auto text-muted-foreground">{bot.role === 'orchestrator' ? '오케스트레이터' : '워커'}</span>
    </button>
    {open && <BotForm key={version} bot={bot} actor={actor} onDone={() => setOpen(false)} />}
  </div>
}

export function BotSettings() {
  const bots = useRows('bots')
  const actors = useRows('actors')
  const actorMap = new Map(actors.map(actor => [String(actor.id), actor]))
  return <section id="bots" className="glass-panel settings-section">
    <h2>봇</h2>
    <MissingBots />
    <div className="grid">{bots.map(bot => <BotItem key={String(bot.actor_id)} bot={bot} actor={actorMap.get(String(bot.actor_id))} />)}</div>
    <div className="grid gap-3 border-t border-hair pt-4">
      <h3>새 봇</h3>
      <BotForm />
    </div>
  </section>
}

export function ConcurrencySetting() {
  const settings = useRows('settings')
  const current = maxRunning(settings)
  const [busy, setBusy] = useState(false)
  return <section className="glass-panel settings-section">
    <h2>동시 실행</h2>
    <form key={current} className="settings-form" onSubmit={async event => {
      event.preventDefault()
      const value = Number(new FormData(event.currentTarget).get('max_running'))
      if (!Number.isInteger(value) || value < 1 || value === current) return
      setBusy(true)
      await store.request('setting.set', { key: 'max_running', value })
      setBusy(false)
    }}>
      <label><span className="sr-only">동시 실행</span><input className="field w-24 font-mono" name="max_running" type="number" min={1} max={99} step={1} defaultValue={current} required /></label>
      <Button type="submit" size="lg" variant="outline" className="mobile-control" disabled={busy}>저장</Button>
    </form>
  </section>
}
