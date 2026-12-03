import { createContext, useContext, type FormEvent, type ReactNode } from 'react'
import { Menu } from '@base-ui/react/menu'
import { Check, Ellipsis } from 'lucide-react'
import { Button } from './components/ui/button'
import type { components } from './generated/api'
import type { usePush } from './push'

// One area's title row: the name, then its main action on the right.
export function AreaHead({ title, children }: { title: string; children?: ReactNode }) {
  return <div className="set-head"><h2>{title}</h2>{children}</div>
}

// A card of rows. With `onSave` it is a form group: one save button, enabled only when something changed.
export function Group({ title, extra, children, className = '', dirty = false, busy = false, onSave }: {
  title?: ReactNode; extra?: ReactNode; children: ReactNode; className?: string
  dirty?: boolean; busy?: boolean; onSave?: () => void | Promise<void>
}) {
  const head = (title !== undefined || extra) && <div className="set-card-head">
    {title !== undefined && <h3>{title}</h3>}
    {extra}
  </div>
  if (!onSave) return <section className={`glass-panel set-card ${className}`}>{head}{children}</section>
  const submit = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    if (dirty && !busy) void onSave()
  }
  // Below the fields, as on a bot's screen, so every settings form saves from the same place.
  return <form className={`glass-panel set-card ${className}`} onSubmit={submit} noValidate>{head}{children}
    <div className="set-card-foot"><Button type="submit" variant={dirty ? 'default' : 'outline'} className="mobile-control" disabled={!dirty || busy}>저장</Button></div>
  </form>
}

export type MenuItem = { label: string; onSelect: () => void; destructive?: boolean; icon?: ReactNode; checked?: boolean }

// The ⋯ on a row: rarely used and destructive actions live here, so the row itself stays quiet.
export function RowMenu({ label, items }: { label: string; items: readonly (MenuItem | 'separator')[] }) {
  return <Menu.Root>
    <Menu.Trigger render={<Button type="button" variant="ghost" size="icon-lg" className="mobile-control" aria-label={label} title={label} />}><Ellipsis /></Menu.Trigger>
    <Menu.Portal>
      <Menu.Positioner sideOffset={4} align="end" collisionPadding={12} className="z-50">
        <Menu.Popup className="solid-popup bg-popover set-menu">
          {items.map((item, index) => item === 'separator'
            ? <Menu.Separator key={index} className="set-menu-sep" />
            : <Menu.Item key={item.label} className="set-menu-item" data-destructive={item.destructive || undefined} onClick={item.onSelect}>
              {item.icon}{item.label}{item.checked && <Check className="ml-auto" />}
            </Menu.Item>)}
        </Menu.Popup>
      </Menu.Positioner>
    </Menu.Portal>
  </Menu.Root>
}

// "12월 3일", the day a token was made.
export function monthDay(iso: string): string {
  const date = new Date(iso)
  return Number.isNaN(date.getTime()) ? '' : `${date.getMonth() + 1}월 ${date.getDate()}일`
}

export type Token = components['schemas']['TokenSummary']
export type TokenList = { tokens?: readonly Token[]; tokensFailed: boolean; reloadTokens: () => void }
// What the settings frame loads once and every area reads: the push state of this device and the API tokens.
export type SettingsData = TokenList & { push: ReturnType<typeof usePush> }
export const SettingsContext = createContext<SettingsData | undefined>(undefined)
export function useSettingsData(): SettingsData {
  const data = useContext(SettingsContext)
  if (!data) throw new Error('Settings data is read outside the settings frame')
  return data
}
