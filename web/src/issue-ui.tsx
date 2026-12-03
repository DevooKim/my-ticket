import { Fragment, useId, useRef, useState, useSyncExternalStore, type ReactElement, type ReactNode } from 'react'
import { Drawer } from '@base-ui/react/drawer'
import { Popover } from '@base-ui/react/popover'
import { Bot, Check, Search, User, X } from 'lucide-react'
import { Button } from './components/ui/button'
import { StatusGlyph } from './glyphs'
import { currentAccount } from './account'
import { useSheetHistory } from './sheet-history'
import { useActor } from './store/hooks'
import type { Project, Row, Status } from './store/model'

export const statuses = {
  in_progress: '진행 중', in_review: '확인 필요', todo: '할 일', backlog: '백로그', done: '완료', canceled: '취소',
} satisfies Record<Status, string>
export const statusKeys = Object.keys(statuses) as Status[]
export const priorities = ['없음', '긴급', '높음', '보통', '낮음']
export const finishText = new Map([['review', '리뷰 요청'], ['merge', '자동 머지'], ['deploy', '자동 배포']])

export function StatusIcon({ status }: { status: Status }) {
  return <StatusGlyph status={status} />
}

export const colors = [
  ['보라', 'oklch(0.74 0.1 300)'], ['초록', 'oklch(0.74 0.1 166)'], ['주황', 'oklch(0.74 0.1 62)'],
  ['파랑', 'oklch(0.74 0.1 250)'], ['분홍', 'oklch(0.74 0.1 355)'], ['노랑', 'oklch(0.74 0.1 96)'],
] as const

export function Dot({ color }: { color: unknown }) {
  return <i className="project-dot" aria-hidden="true" style={{ backgroundColor: String(color ?? colors[0][1]) }} />
}

export function ProjectName({ project }: { project: Project }) {
  return <span className="inline-flex min-w-0 items-center gap-2"><Dot color={project.color} /><span className="truncate">{project.name}</span></span>
}

// Another member's bot carries its owner's name: "sonnet · 민지" (SPEC §10.2).
export function actorLabel(actor: Row, owner: Row | undefined, me: string): string {
  return actor.kind === 'bot' && owner && owner.id !== me ? `${String(actor.name)} · ${String(owner.name)}` : String(actor.name)
}

export function ActorName({ actor, badge = false }: { actor?: Row; badge?: boolean }) {
  const owner = useActor(typeof actor?.owner_id === 'string' ? actor.owner_id : '')
  if (!actor) return <span className="truncate text-faint">담당자 없음</span>
  const bot = actor.kind === 'bot'
  const name = actorLabel(actor, owner, currentAccount() ?? '')
  return badge ? <span className={`actor-tag ${bot ? 'rounded-[6px] font-mono' : 'rounded-full'}`} title={name}>{name}</span>
    : <>{bot ? <Bot /> : <User />}<span className={`truncate ${bot ? 'font-mono' : ''}`}>{name}</span></>
}

export const phoneQuery = '(width < 768px)'
function subscribePhone(change: () => void) {
  const media = matchMedia(phoneQuery)
  media.addEventListener('change', change)
  return () => media.removeEventListener('change', change)
}
const isPhone = () => matchMedia(phoneQuery).matches
const serverDesktop = () => false
export const usePhone = () => useSyncExternalStore(subscribePhone, isPhone, serverDesktop)

export function Sheet({ title, open, onOpenChange, trigger, children, panelClass = '', quiet = false }: {
  title: string; open?: boolean; onOpenChange?: (open: boolean) => void; trigger?: ReactElement; children: ReactNode; panelClass?: string; quiet?: boolean
}) {
  const [own, setOwn] = useState(false)
  const visible = open ?? own
  const change = (next: boolean) => {
    setOwn(next)
    onOpenChange?.(next)
  }
  useSheetHistory(visible, () => change(false))
  return <Drawer.Root open={visible} onOpenChange={change} swipeDirection="down">
    {trigger && <Drawer.Trigger render={trigger} />}
    <Drawer.VirtualKeyboardProvider>
    <Drawer.Portal>
      <Drawer.Backdrop className="sheet-scrim" />
      <Drawer.Viewport className="sheet-viewport">
        <Drawer.Popup className={`sheet-popup solid-popup bg-popover ${panelClass}`}>
          <div className="sheet-handle" aria-hidden="true" />
          <div className={quiet ? 'sr-only' : 'flex items-center justify-between gap-4'}>
            <Drawer.Title className="text-xl font-medium">{title}</Drawer.Title>
            <Drawer.Close render={<Button variant="ghost" size="icon" className="mobile-control" aria-label="닫기"><X /></Button>} />
          </div>
          <Drawer.Content className="sheet-content">{children}</Drawer.Content>
        </Drawer.Popup>
      </Drawer.Viewport>
    </Drawer.Portal>
    </Drawer.VirtualKeyboardProvider>
  </Drawer.Root>
}

// group names the heading a choice sits under; choices of one group come together.
export type Choice = { id: string; label: string; content?: ReactNode; group?: string }

// What a picker draws for a search: all matches, or the first limit of them
// with `more` set. The search always runs over every choice.
export function pickerResults(choices: readonly Choice[], query: string, limit?: number): { shown: Choice[]; more: boolean } {
  const needle = query.trim().toLowerCase()
  const found = choices.filter(choice => !needle || choice.label.toLowerCase().includes(needle))
  return limit === undefined || found.length <= limit ? { shown: found, more: false } : { shown: found.slice(0, limit), more: true }
}

export function Picker({ label, choices, selected, onSelect, trigger, className = 'property-badge', multiple = false, open: controlled, onOpenChange, extra, footer, limit }: {
  label: string; choices: readonly Choice[]; selected: string | readonly string[]; onSelect: (id: string) => void;
  trigger: ReactNode; className?: string; multiple?: boolean; open?: boolean; onOpenChange?: (open: boolean) => void
  // A choice made from what was typed in the search box, for values the list does not have.
  extra?: (query: string) => Choice | undefined
  // Below the options: where the list came from.
  footer?: ReactNode
  // Draw only this many matches, then say there are more to search for. For
  // lists that can hold thousands of choices.
  limit?: number
}) {
  const phone = usePhone()
  const [inner, setOpen] = useState(false)
  const open = controlled ?? inner
  const [query, setQuery] = useState('')
  const id = useId()
  const search = useRef<HTMLInputElement>(null)
  const typed = open && extra ? extra(query.trim()) : undefined
  const { shown, more } = open ? pickerResults(choices, query, limit) : { shown: [], more: false }
  const results = [...shown, ...(typed ? [typed] : [])]
  const setVisible = (visible: boolean) => {
    setOpen(visible)
    onOpenChange?.(visible)
    if (!visible) setQuery('')
  }
  const isSelected = (id: string) => typeof selected === 'string' ? selected === id : selected.includes(id)
  const description = choices.filter(choice => isSelected(choice.id)).map(choice => choice.label).join(', ')
  const button = <button type="button" className={className} aria-label={label} aria-description={description || undefined} title={description ? `${label}: ${description}` : label}>{trigger}</button>
  const content = <>
    <label className="picker-search" htmlFor={id}><Search /><input id={id} ref={search} autoComplete="off" aria-label={`${label} 검색`} placeholder={`${label} 검색`} value={query} onChange={event => setQuery(event.target.value)} /></label>
    <div role="group" aria-label={label} className="picker-options" onKeyDown={event => {
      if (event.key !== 'ArrowDown' && event.key !== 'ArrowUp') return
      const buttons = [...event.currentTarget.querySelectorAll('button')]
      const index = buttons.indexOf(event.target as HTMLButtonElement)
      const next = buttons[index + (event.key === 'ArrowDown' ? 1 : -1)]
      if (next) { event.preventDefault(); next.focus() }
      else if (event.key === 'ArrowUp') { event.preventDefault(); search.current?.focus() }
    }}>
      {results.map((choice, index) => <Fragment key={choice.id}>
        {choice.group && choice.group !== results[index - 1]?.group && <p className="picker-group">{choice.group}</p>}
        <button type="button" aria-pressed={isSelected(choice.id)} onClick={() => {
          onSelect(choice.id)
          if (!multiple) setVisible(false)
        }}>{choice.content ?? choice.label}<span className="picker-check">{isSelected(choice.id) && <Check />}</span></button>
      </Fragment>)}
      {more && <p className="p-2 text-muted-foreground">검색해서 더 찾기</p>}
      {!results.length && <p className="p-2 text-muted-foreground">검색 결과 없음</p>}
    </div>
    {footer}
  </>
  return phone ? <Sheet title={label} open={open} onOpenChange={setVisible} trigger={button} panelClass="picker-sheet">{content}</Sheet>
    : <Popover.Root open={open} onOpenChange={setVisible}>
      <Popover.Trigger render={button} />
      <Popover.Portal>
        <Popover.Positioner sideOffset={8} collisionPadding={12} className="z-50">
          <Popover.Popup initialFocus={search} className="solid-popup bg-popover picker-popover">{content}</Popover.Popup>
        </Popover.Positioner>
      </Popover.Portal>
    </Popover.Root>
}
