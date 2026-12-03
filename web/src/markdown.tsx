import { useMemo, useState, type KeyboardEvent, type MouseEvent } from 'react'
import { Dialog } from '@base-ui/react/dialog'
import { X } from 'lucide-react'
import { micromark } from 'micromark'
import { withAccount } from './account'
import { attachmentPath } from './attachments'
import { Button } from './components/ui/button'
import { ZoomImage } from './zoom-image'

// micromark always writes images as `<img src alt [title] />` with every value attribute-escaped, and
// escapes any literal `<img` in the source. That fixed shape lets us rewrite them without a DOM.
const imageTag = /<img src="([^"]*)" alt="([^"]*)"((?: title="[^"]*")?) \/>/g

// Only our own attachment files are drawn. A remote image would be fetched on every view (a tracking
// pixel for whoever wrote the ticket), so it shows as a link instead.
function limitImages(html: string): string {
  return html.replace(imageTag, (_tag, src: string, alt: string, title: string) => {
    if (attachmentPath.test(src)) return `<img src="${withAccount(src)}" alt="${alt}"${title} loading="lazy" decoding="async" tabindex="0">`
    return src ? `<a href="${src}">${alt || src}</a>` : alt
  })
}

// micromark escapes raw HTML and drops unsafe URL protocols (javascript:, data:, vbscript:) unless
// told otherwise, so its output is safe to inject. Do not pass allowDangerous* options here.
export function renderMarkdown(source: string): string {
  return limitImages(micromark(source))
}

type Viewed = { src: string; alt: string }

function ImageViewer({ image, onClose }: { image?: Viewed; onClose: () => void }) {
  return <Dialog.Root open={image !== undefined} onOpenChange={open => { if (!open) onClose() }}>
    <Dialog.Portal>
      <Dialog.Backdrop className="sheet-scrim" />
      <Dialog.Popup className="image-viewer" aria-label="이미지 크게 보기">
        <Dialog.Title className="sr-only">{image?.alt || '이미지'}</Dialog.Title>
        {image && <ZoomImage key={image.src} src={image.src} alt={image.alt} />}
        <Dialog.Close render={<Button variant="ghost" size="icon" className="image-viewer-close mobile-control" aria-label="닫기"><X /></Button>} />
      </Dialog.Popup>
    </Dialog.Portal>
  </Dialog.Root>
}

export function Markdown({ source }: { source: string }) {
  const html = useMemo(() => renderMarkdown(source), [source])
  const [viewed, setViewed] = useState<Viewed>()
  const open = (target: EventTarget | null) => {
    if (!(target instanceof HTMLImageElement)) return false
    setViewed({ src: target.getAttribute('src') ?? '', alt: target.getAttribute('alt') ?? '' })
    return true
  }
  function click(event: MouseEvent<HTMLDivElement>) {
    if (open(event.target)) return
    const link = event.target instanceof Element ? event.target.closest('a') : null
    const href = link?.getAttribute('href')
    if (!link || !href) return
    event.preventDefault()
    window.open(href, '_blank', 'noopener,noreferrer')
  }
  function key(event: KeyboardEvent<HTMLDivElement>) {
    if ((event.key === 'Enter' || event.key === ' ') && open(event.target)) event.preventDefault()
  }
  return <>
    {/* Delegated: the HTML is injected, so images cannot carry React handlers. They are focusable via tabindex. */}
    <div className="markdown" onClick={click} onKeyDown={key} dangerouslySetInnerHTML={{ __html: html }} />
    <ImageViewer image={viewed} onClose={() => setViewed(undefined)} />
  </>
}
