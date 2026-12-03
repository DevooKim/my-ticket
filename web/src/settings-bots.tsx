import { useState } from 'react'
import { Link } from '@tanstack/react-router'
import { Switch } from '@base-ui/react/switch'
import { ChevronRight, Plus } from 'lucide-react'
import { Button } from './components/ui/button'
import { ActorName } from './issue-ui'
import { MissingBots } from './model-fields'
import { botSpec, maxRunning } from './runs'
import { store, useRows } from './store/hooks'
import type { Row } from './store/model'

export const botRoleName = (bot: Row) => bot.role === 'orchestrator' ? '오케스트레이터' : '워커'

// A bot's on/off switch for every list that shows bots. It saves at once; the form has no such field.
export function BotSwitch({ bot, actor }: { bot: Row; actor?: Row }) {
  return <label className="bot-toggle">
    <Switch.Root className="switch" aria-label={`${String(actor?.name ?? '')} 켜짐`} checked={bot.enabled !== false}
      onCheckedChange={enabled => { void store.request('bot.update', { id: bot.actor_id, patch: { enabled } }) }}>
      <Switch.Thumb className="switch-thumb" />
    </Switch.Root>
  </label>
}

export function NewBotButton({ variant = 'default' }: { variant?: 'default' | 'outline' }) {
  return <Button render={<Link to="/settings/bots/new" />} nativeButton={false} variant={variant} className="mobile-control"><Plus />새 봇</Button>
}

// The bots as a list: switch, name, what it runs, role. A row opens that bot's settings; adding one is its own screen.
export function BotSettings() {
  const bots = useRows('bots')
  const actors = useRows('actors')
  const actorMap = new Map(actors.map(actor => [String(actor.id), actor]))
  const name = (bot: Row) => String(actorMap.get(String(bot.actor_id))?.name ?? '')
  const sorted = [...bots].sort((a, b) => name(a).localeCompare(name(b)))
  return <section id="bots" className="glass-panel settings-section">
    <div className="bot-title"><h2>봇</h2><NewBotButton /></div>
    <MissingBots />
    {sorted.length > 0 ? <div className="bot-list">{sorted.map(bot => {
      const actor = actorMap.get(String(bot.actor_id))
      return <div key={String(bot.actor_id)} className="bot-line">
        <BotSwitch bot={bot} actor={actor} />
        <Link to="/settings/bots/$botId" params={{ botId: String(bot.actor_id) }} className="bot-link">
          {actor && <ActorName actor={actor} badge />}
          <span className="bot-role text-muted-foreground">{botRoleName(bot)}</span>
          <span className="bots-spec">{botSpec(bot)}</span>
          <ChevronRight className="bot-go" aria-hidden="true" />
        </Link>
      </div>
    })}</div> : <p className="text-muted-foreground">봇 없음</p>}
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
