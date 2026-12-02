import { expect, test } from 'vitest'
import { shortcutFor, type KeyInput } from './keys'

const press = (over: Partial<KeyInput>): KeyInput => ({ key: '', code: '', keyCode: 0, metaKey: false, ctrlKey: false, altKey: false, shiftKey: false, isComposing: false, target: { tagName: 'BODY' } as unknown as EventTarget, ...over })
const field = { tagName: 'INPUT' } as unknown as EventTarget
const button = { tagName: 'BUTTON', closest: () => ({}) } as unknown as EventTarget

test.each([
  [{ key: 'c', code: 'KeyC' }, 'create'],
  [{ key: 's', code: 'KeyS' }, 'status'],
  [{ key: 'a', code: 'KeyA' }, 'assignee'],
  [{ key: 'p', code: 'KeyP' }, 'priority'],
  [{ key: 'j', code: 'KeyJ' }, 'down'],
  [{ key: 'k', code: 'KeyK' }, 'up'],
  [{ key: 'Enter', code: 'Enter' }, 'open'],
  [{ key: 'Escape', code: 'Escape' }, 'close'],
  [{ key: '?', code: 'Slash', shiftKey: true }, 'help'],
  [{ key: '/', code: 'Slash' }, 'search'],
  [{ key: 'k', code: 'KeyK', metaKey: true }, 'palette'],
  [{ key: 'k', code: 'KeyK', ctrlKey: true }, 'palette'],
  // Korean layout: the key reports a jamo but the physical key is still C.
  [{ key: 'ㅊ', code: 'KeyC' }, 'create'],
] as const)('maps %j to %s', (over, expected) => {
  expect(shortcutFor(press(over))).toBe(expected)
})

test('single letters do nothing while typing', () => {
  for (const code of ['KeyC', 'KeyS', 'KeyJ']) expect(shortcutFor(press({ code, target: field }))).toBeUndefined()
  expect(shortcutFor(press({ key: 'Enter', target: field }))).toBeUndefined()
  expect(shortcutFor(press({ key: 'Escape', target: { tagName: 'DIV', isContentEditable: true } as unknown as EventTarget }))).toBeUndefined()
  // The palette chord still works from a text field.
  expect(shortcutFor(press({ code: 'KeyK', metaKey: true, target: field }))).toBe('palette')
})

test('nothing fires while an IME is composing', () => {
  expect(shortcutFor(press({ code: 'KeyC', isComposing: true }))).toBeUndefined()
  expect(shortcutFor(press({ key: 'Process', code: 'KeyC', keyCode: 229 }))).toBeUndefined()
  expect(shortcutFor(press({ code: 'KeyK', metaKey: true, isComposing: true }))).toBeUndefined()
  expect(shortcutFor(press({ key: 'Enter', isComposing: true }))).toBeUndefined()
})

test('modified keys and focused buttons are left to the browser', () => {
  expect(shortcutFor(press({ code: 'KeyC', metaKey: true }))).toBeUndefined()
  expect(shortcutFor(press({ code: 'KeyS', ctrlKey: true }))).toBeUndefined()
  expect(shortcutFor(press({ code: 'KeyA', altKey: true }))).toBeUndefined()
  expect(shortcutFor(press({ code: 'KeyC', shiftKey: true }))).toBeUndefined()
  expect(shortcutFor(press({ key: 'Enter', target: button }))).toBeUndefined()
  expect(shortcutFor(press({ key: 'x', code: 'KeyX' }))).toBeUndefined()
})
