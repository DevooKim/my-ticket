import { readFileSync } from 'node:fs'
import { expect, test } from 'vitest'

const read = (path: string) => readFileSync(new URL(path, import.meta.url), 'utf8')

// jsdom has no layout or media queries, so these guard the rules that stop iOS from zooming the page. The computed font size of
// every field on a real touch viewport is checked in a browser when the screens change.
test('the viewport locks page zoom', () => {
  const viewport = /<meta name="viewport" content="([^"]*)"/.exec(read('../index.html'))?.[1] ?? ''
  expect(viewport).toContain('maximum-scale=1')
  expect(viewport).toContain('user-scalable=no')
})

test('every kind of field is 16px on touch devices', () => {
  const css = read('./app.css')
  const block = /@media \(pointer: coarse\) \{(.*?)\n\}/s.exec(css)?.[1] ?? ''
  for (const selector of ['input', 'textarea', 'select', '[contenteditable]']) expect(block).toContain(selector)
  expect(block).toMatch(/font-size: 16px !important/)
})

test('pressable elements opt out of double tap zoom', () => {
  expect(read('./app.css')).toMatch(/:where\([^)]*\bbutton\b[^)]*\) \{ touch-action: manipulation; \}/)
})
