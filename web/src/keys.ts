export type Shortcut = 'create' | 'status' | 'assignee' | 'priority' | 'down' | 'up' | 'open' | 'close' | 'palette' | 'help' | 'search'

export type KeyInput = {
  key: string
  code: string
  keyCode: number
  metaKey: boolean
  ctrlKey: boolean
  altKey: boolean
  shiftKey: boolean
  isComposing: boolean
  target: EventTarget | null
}

type Element = { tagName?: string; isContentEditable?: boolean; closest?: (selector: string) => unknown }

const editable = new Set(['INPUT', 'TEXTAREA', 'SELECT'])
const interactive = 'a, button, summary, [role="button"], [role="option"], [role="menuitem"]'

export function isEditable(target: EventTarget | null) {
  const element = target as Element | null
  return element != null && (editable.has(element.tagName ?? '') || element.isContentEditable === true)
}

// Letters go by physical key, so the shortcuts also work while the Korean layout is active.
const letters: Record<string, Shortcut> = { KeyC: 'create', KeyS: 'status', KeyA: 'assignee', KeyP: 'priority', KeyJ: 'down', KeyK: 'up' }

export function shortcutFor(input: KeyInput): Shortcut | undefined {
  // keyCode 229 is how browsers report keys that an IME is still handling.
  if (input.isComposing || input.keyCode === 229) return undefined
  const chord = input.metaKey || input.ctrlKey
  if (chord && !input.altKey && !input.shiftKey && input.code === 'KeyK') return 'palette'
  if (chord || input.altKey || isEditable(input.target)) return undefined
  const element = input.target as Element | null
  if (input.key === 'Enter') return element?.closest?.(interactive) ? undefined : 'open'
  if (input.key === 'Escape') return 'close'
  if (input.key === '?') return 'help'
  if (input.shiftKey) return undefined
  if (input.key === '/') return 'search'
  return letters[input.code]
}

export const shortcutList: readonly { keys: readonly string[]; label: string }[] = [
  { keys: ['C'], label: '새 이슈' },
  { keys: ['⌘', 'K'], label: '명령 팔레트' },
  { keys: ['J'], label: '아래 이슈' },
  { keys: ['K'], label: '위 이슈' },
  { keys: ['Enter'], label: '이슈 열기' },
  { keys: ['S'], label: '상태' },
  { keys: ['A'], label: '담당자' },
  { keys: ['P'], label: '우선순위' },
  { keys: ['E'], label: '승인' },
  { keys: ['R'], label: '수정 요청' },
  { keys: ['/'], label: '검색' },
  { keys: ['Esc'], label: '닫기' },
  { keys: ['?'], label: '단축키 목록' },
]
