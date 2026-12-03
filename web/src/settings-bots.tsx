import { Link } from '@tanstack/react-router'
import { Switch } from '@base-ui/react/switch'
import { ChevronRight, Plus } from 'lucide-react'
import { Button } from './components/ui/button'
import { ActorName } from './issue-ui'
import { botGroups } from './bot-runners'
import { MissingBots } from './model-fields'
import { useNow } from './run-block'
import { botSpec, runnerState, runnerStateText } from './runs'
import { AreaHead, Group } from './settings-ui'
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

export function NewBotButton({ variant = 'default', to }: { variant?: 'default' | 'outline'; to: '/bots/new' | '/settings/bots/new' }) {
  return <Button render={<Link to={to} />} nativeButton={false} variant={variant} className="mobile-control"><Plus />새 봇</Button>
}

// The bots as a list, under the runner each runs on: switch, name, what it runs, role. A row opens that bot's
// settings; adding one is its own screen. With one runner there is one card and no runner title.
export function BotSettings() {
  const bots = useRows('bots')
  const actors = useRows('actors')
  const runners = useRows('runners')
  const now = useNow()
  const actorMap = new Map(actors.map(actor => [String(actor.id), actor]))
  const name = (bot: Row) => String(actorMap.get(String(bot.actor_id))?.name ?? '')
  const sorted = [...bots].sort((a, b) => name(a).localeCompare(name(b)))
  const groups = botGroups(sorted, runners)
  const named = groups.length > 1
  // Same shape as the other areas: the title row outside, the rows in a card.
  return <div className="settings-stack">
    <AreaHead title="봇"><NewBotButton to="/settings/bots/new" /></AreaHead>
    {groups.map(group => <Group key={String(group.runner?.id ?? '')} title={named && group.runner ? <RunnerTitle runner={group.runner} now={now} /> : undefined}>
      {group.runner && <MissingBots runner={group.runner} />}
      {group.bots.map(bot => {
        const actor = actorMap.get(String(bot.actor_id))
        return <div key={String(bot.actor_id)} className="set-row bot-line">
          <BotSwitch bot={bot} actor={actor} />
          <Link to="/settings/bots/$botId" params={{ botId: String(bot.actor_id) }} className="bot-link">
            {actor && <ActorName actor={actor} badge />}
            <span className="bot-role text-muted-foreground">{botRoleName(bot)}</span>
            <span className="bots-spec">{botSpec(bot)}</span>
            <ChevronRight className="bot-go" aria-hidden="true" />
          </Link>
        </div>
      })}
      {group.bots.length === 0 && <p className="set-row text-muted-foreground">봇 없음</p>}
    </Group>)}
    {groups.length === 0 && <Group><p className="set-row text-muted-foreground">봇 없음</p></Group>}
  </div>
}

// A runner's name over its bots, with its state, as in the runner settings.
export function RunnerTitle({ runner, now }: { runner: Row; now: number }) {
  const state = runnerState(runner, now)
  return <span className="runner-title">
    <span className="led" data-on={state === 'connected' || undefined} data-state={state} aria-hidden="true" />
    <span className="truncate">{String(runner.name)}</span>
    <span className="set-sub">{runnerStateText[state]}</span>
  </span>
}
