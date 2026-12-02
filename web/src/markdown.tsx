import { useMemo, type MouseEvent } from 'react'
import { micromark } from 'micromark'

// micromark escapes raw HTML and drops unsafe URL protocols (javascript:, data:, vbscript:) unless
// told otherwise, so its output is safe to inject. Do not pass allowDangerous* options here.
export function renderMarkdown(source: string): string {
  return micromark(source)
}

function openExternal(event: MouseEvent<HTMLDivElement>) {
  const link = event.target instanceof Element ? event.target.closest('a') : null
  const href = link?.getAttribute('href')
  if (!link || !href) return
  event.preventDefault()
  window.open(href, '_blank', 'noopener,noreferrer')
}

export function Markdown({ source }: { source: string }) {
  const html = useMemo(() => renderMarkdown(source), [source])
  return <div className="markdown" onClick={openExternal} dangerouslySetInnerHTML={{ __html: html }} />
}
