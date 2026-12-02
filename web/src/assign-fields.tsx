import { useId, useMemo, useState, type KeyboardEvent, type ReactNode } from 'react'
import { botBlank } from './runs'
import { useRows } from './store/hooks'
import type { Row } from './store/model'

export function Suggestions({ id, values }: { id: string; values: readonly string[] }) {
  return <datalist id={id}>{values.map(value => <option key={value} value={value} />)}</datalist>
}

// Models and efforts already in use are offered as suggestions, since the set depends on each ADE.
export function useSuggestions() {
  const bots = useRows('bots')
  const issues = useRows('issues')
  const runs = useRows('runs')
  return useMemo(() => {
    const collect = (...pairs: [readonly Row[], string][]) => [...new Set(pairs.flatMap(([rows, field]) => rows.map(row => row[field]).filter(value => typeof value === 'string' && value !== '')))].sort() as string[]
    return {
      models: collect([bots, 'model'], [issues, 'assign_model'], [runs, 'model']),
      efforts: collect([bots, 'effort'], [issues, 'assign_effort'], [runs, 'effort']),
    }
  }, [bots, issues, runs])
}


const enterToBlur = (event: KeyboardEvent<HTMLInputElement>) => {
  if (event.key === 'Enter') { event.preventDefault(); event.currentTarget.blur() }
}

// Model and effort for an issue whose bot leaves them open. Typing is optional; empty means the ADE's default.
// `wrap` lets the caller place each input in its own row.
export function AssignFields({ bot, model, effort, onModel, onEffort, onBlur, wrap = (_, node) => node }: {
  bot: Row; model: string; effort: string; onModel: (value: string) => void; onEffort: (value: string) => void; onBlur?: () => void
  wrap?: (label: string, node: ReactNode) => ReactNode
}) {
  const id = useId()
  const { models, efforts } = useSuggestions()
  return <>
    {botBlank(bot, 'model') && wrap('모델', <input key="model" className="field" aria-label="모델" placeholder="모델은 실행할 때 선택" list={`${id}-models`} autoComplete="off" value={model} onChange={event => onModel(event.target.value)} onBlur={onBlur} onKeyDown={enterToBlur} />)}
    {botBlank(bot, 'effort') && wrap('Effort', <input key="effort" className="field" aria-label="Effort" placeholder="Effort는 실행할 때 선택" list={`${id}-efforts`} autoComplete="off" value={effort} onChange={event => onEffort(event.target.value)} onBlur={onBlur} onKeyDown={enterToBlur} />)}
    <Suggestions id={`${id}-models`} values={models} />
    <Suggestions id={`${id}-efforts`} values={efforts} />
  </>
}

// Saves on blur or Enter; used for the properties of an issue that already has a bot.
export function AssignOverrides({ issue, bot, update, wrap }: { issue: Row; bot: Row; update: (fields: Row) => void; wrap?: (label: string, node: ReactNode) => ReactNode }) {
  const [draft, setDraft] = useState<{ model?: string; effort?: string }>({})
  const model = draft.model ?? String(issue.assign_model ?? '')
  const effort = draft.effort ?? String(issue.assign_effort ?? '')
  function commit() {
    const patch: Row = {
      ...(draft.model !== undefined && draft.model.trim() !== String(issue.assign_model ?? '') && { assign_model: draft.model.trim() || null }),
      ...(draft.effort !== undefined && draft.effort.trim() !== String(issue.assign_effort ?? '') && { assign_effort: draft.effort.trim() || null }),
    }
    setDraft({})
    if (Object.keys(patch).length) update(patch)
  }
  return <AssignFields bot={bot} model={model} effort={effort} wrap={wrap}
    onModel={value => setDraft({ ...draft, model: value })} onEffort={value => setDraft({ ...draft, effort: value })} onBlur={commit} />
}
