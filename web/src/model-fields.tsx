import { useMemo, useState, type KeyboardEvent, type ReactNode } from 'react'
import { ChevronsUpDown } from 'lucide-react'
import { api } from './api'
import { Button } from './components/ui/button'
import { Picker, type Choice } from './issue-ui'
import { adeChoices, adesWithoutBot, effortsFor, inList, runnerCatalogs, type ADEChoices, type DetectionSource } from './models'
import './models.css'
import { useNow } from './run-block'
import { adeName, formatDuration, runnerADEs } from './runs'
import { store, useRows } from './store/hooks'
import { uuid7, type Row } from './store/model'

export const modelPlaceholder = '모델은 실행할 때 선택'
export const effortPlaceholder = 'Effort는 실행할 때 선택'

// What the runners found for one ADE, merged. Re-reads as the clock ticks so "5분 전 감지" stays true.
export function useADEChoices(ade: string): ADEChoices {
  const runners = useRows('runners')
  const now = useNow()
  return useMemo(() => adeChoices(runners, ade, now), [runners, ade, now])
}

// An ADE that reported its efforts as none (agy) has no Effort field; one nobody reported on keeps a text field.
export const showsEffort = (choices: ADEChoices, model: string) => !choices.reported || effortsFor(choices, model).length > 0

function ago(source: DetectionSource, now: number) {
  return source.at === undefined ? '' : `${formatDuration(now - source.at)} 전 감지`
}

// Where the list came from and how old it is; a runner that is off still shows its last list.
function Sources({ sources, now, shown }: { sources: readonly DetectionSource[]; now: number; shown?: boolean }) {
  const named = sources.length > 1
  const lines = sources.map(source => [
    named ? source.name : '',
    source.error ? '감지 실패' : ago(source, now),
    source.connected ? '' : '러너 연결 끊김',
  ].filter(Boolean).join(' · ')).filter(Boolean)
  if (!lines.length) return null
  return <div className={shown ? 'model-sources text-faint' : 'model-sources p-2 text-faint'}>{lines.map((line, index) => <div key={index}>{line}</div>)}</div>
}

const enterToBlur = (event: KeyboardEvent<HTMLInputElement>) => {
  if (event.key === 'Enter') { event.preventDefault(); event.currentTarget.blur() }
}

// Model or effort for a bot: picked from what the runners detected, with a way to type a value the list lacks.
// `onChange(value, picked)` tells a pick (save at once) from typing (save on blur).
export function ChoiceField({ kind, ade, model = '', value, onChange, onBlur, boxed, className, empty }: {
  kind: 'model' | 'effort'; ade: string; model?: string; value: string
  onChange: (value: string, picked: boolean) => void; onBlur?: () => void
  // What the empty choice is called; the bot's own settings say it is left for whoever assigns the issue.
  empty?: string
  // A boxed field sits in a form like the other inputs; otherwise it is a property badge (or `className`).
  boxed?: boolean; className?: string
}) {
  const choices = useADEChoices(ade)
  const now = useNow()
  const label = kind === 'model' ? '모델' : 'Effort'
  const placeholder = empty ?? (kind === 'model' ? modelPlaceholder : effortPlaceholder)
  const options: Choice[] = kind === 'model'
    ? choices.models.map(item => ({
      id: item.id, label: item.label ? `${item.id} ${item.label}` : item.id,
      content: <><span className="truncate">{item.id}</span>{choices.sources.length > 1 && <span className="model-runners text-faint">{item.runners.join(', ')}</span>}</>,
    }))
    : effortsFor(choices, model).map(item => ({ id: item, label: item }))
  const failed = choices.sources.filter(source => source.error)
  if (kind === 'effort' && !showsEffort(choices, model)) return null
  // Without a list there is nothing to pick from: the person types, and hears why when detection failed.
  if (!choices.reported || !options.length) {
    const reason = failed[0]?.error
    return <span className="model-plain">
      <input className="field" aria-label={label} placeholder={placeholder} autoComplete="off" value={value}
        onChange={event => onChange(event.target.value, false)} onBlur={onBlur} onKeyDown={enterToBlur} />
      {failed.length > 0 && <span className="model-note text-faint" title={reason}>감지 실패{boxed && reason ? ` · ${reason}` : ''}</span>}
    </span>
  }
  const listed = kind === 'effort' || value === '' || inList(choices, value)
  return <Picker label={label} className={boxed ? 'field picker-field' : className} selected={value} choices={[{ id: '', label: placeholder }, ...options]}
    trigger={<><span className="truncate">{value || placeholder}</span>{!listed && <span className="model-unlisted text-faint">목록에 없음</span>}{boxed && <ChevronsUpDown className="ml-auto" aria-hidden="true" />}</>}
    extra={query => query && !options.some(item => item.id === query) ? { id: query, label: query, content: <span className="truncate">직접 입력: {query}</span> } : undefined}
    footer={<Sources sources={choices.sources} now={now} />}
    onSelect={id => { onChange(id, true) }} />
}

// An ADE a runner has that no bot uses: one tap makes a bot for it, with the model and effort left open.
export function MissingBots() {
  const runners = useRows('runners')
  const bots = useRows('bots')
  const actors = useRows('actors')
  const [busy, setBusy] = useState(false)
  const missing = adesWithoutBot(bots, [...new Set(runners.flatMap(runnerADEs))])
  if (!missing.length) return null
  async function create(ade: string) {
    const taken = new Set(actors.map(actor => String(actor.name).toLowerCase()))
    let name = ade
    for (let n = 2; taken.has(name.toLowerCase()); n++) name = `${ade}-${n}`
    setBusy(true)
    await store.request('bot.create', { id: uuid7(), name, ade, role: 'worker', scope: 'commit', instructions: '', enabled: true })
    setBusy(false)
  }
  return <div className="grid gap-2">{missing.map(ade => <div key={ade} className="missing-bot">
    <span className="text-muted-foreground">{adeName(ade)} 봇 없음</span>
    <Button type="button" variant="outline" className="mobile-control" disabled={busy} onClick={() => void create(ade)}>봇 만들기</Button>
  </div>)}</div>
}

// Asks a connected runner to look for models again; the new list arrives through sync.
export function DetectButton({ runnerId, children }: { runnerId: string; children?: ReactNode }) {
  const [busy, setBusy] = useState(false)
  return <Button type="button" variant="outline" className="mobile-control" disabled={busy} onClick={async () => {
    setBusy(true)
    try {
      await api('POST', `/api/runners/${encodeURIComponent(runnerId)}/detect-models`)
    } catch {
      store.notify('모델 감지')
    }
    setBusy(false)
  }}>{busy ? '감지 중' : children ?? '다시 감지'}</Button>
}

// One line per runner in settings: how many models each ADE has, which failed, and when it was last detected.
export function RunnerModels({ runner, now }: { runner: Row; now: number }) {
  const catalogs = runnerCatalogs(runner)
  if (!catalogs.length) return null
  const at = typeof runner.models_at === 'string' ? Date.parse(runner.models_at) : Number.NaN
  const parts = catalogs.map(catalog => `${adeName(catalog.ade)} ${catalog.error ? '감지 실패' : `모델 ${catalog.models.length}개`}`)
  if (!Number.isNaN(at)) parts.push(`${formatDuration(now - at)} 전 감지`)
  const failures = catalogs.filter(catalog => catalog.error).map(catalog => `${adeName(catalog.ade)}: ${catalog.error}`).join('\n')
  return <div className="bots-spec" title={failures || undefined}>{parts.join(' · ')}</div>
}
