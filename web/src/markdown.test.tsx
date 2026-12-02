import { renderToStaticMarkup } from 'react-dom/server'
import { expect, test } from 'vitest'
import { Markdown, renderMarkdown } from './markdown'

const render = renderMarkdown

// Attribute names of every real tag; quoted values (which may contain escaped text) are skipped.
function attributeNames(html: string): string[] {
  const names: string[] = []
  for (const tag of html.matchAll(/<[a-z][^\s>/]*((?:\s+[^\s=>/]+(?:="[^"]*")?)*)\s*\/?>/gi)) {
    for (const attribute of (tag[1] ?? '').matchAll(/([^\s=]+)(?:="[^"]*")?/g)) names.push((attribute[1] ?? '').toLowerCase())
  }
  return names
}

test('renders common markdown', () => {
  const html = renderToStaticMarkup(<Markdown source={'# 제목\n\n**굵게**와 `코드`\n\n- 하나\n- 둘\n\n[문서](https://example.com/a)'} />)
  expect(html).toContain('<h1>제목</h1>')
  expect(html).toContain('<strong>굵게</strong>')
  expect(html).toContain('<code>코드</code>')
  expect(html).toContain('<li>둘</li>')
  expect(html).toContain('<a href="https://example.com/a">문서</a>')
})

test('does not emit executable markup', () => {
  const attacks = [
    '<script>alert(1)</script>',
    '<img src=x onerror="alert(1)">',
    '<a href="javascript:alert(1)">클릭</a>',
    '<svg onload=alert(1)>',
    '<iframe src="https://example.com"></iframe>',
    '<div onclick="alert(1)">x</div>',
    '[x](javascript:alert(1))',
    '[x](JaVaScRiPt:alert(1))',
    '[x](data:text/html;base64,PHNjcmlwdD5hbGVydCgxKTwvc2NyaXB0Pg==)',
    '[x](vbscript:msgbox(1))',
    '![x](javascript:alert(1))',
    '[x](https://example.com "a\\" onmouseover=\\"alert(1)")',
    '`<script>alert(1)</script>`',
    '```html\n<script>alert(1)</script>\n```',
  ]
  for (const attack of attacks) {
    const html = render(attack)
    // Any real tag would show up as an element; escaped text only contains &lt;.
    expect(html, attack).not.toMatch(/<(script|svg|iframe|div|style)\b/i)
    if (!attack.startsWith('![')) expect(html, attack).not.toMatch(/<img\b/i)
    expect(html, attack).not.toMatch(/href="\s*(javascript|data|vbscript):/i)
    expect(html, attack).not.toMatch(/src="\s*(javascript|data|vbscript):/i)
    expect(attributeNames(html).filter(name => name.startsWith('on')), attack).toEqual([])
  }
})

test('the attribute check sees event handlers', () => {
  expect(attributeNames('<img src="x" onerror="a">')).toEqual(['src', 'onerror'])
  expect(attributeNames('<a title="x&quot; onclick=&quot;y">z</a>')).toEqual(['title'])
})
