import { useEffect, useRef, useState, type ClipboardEvent, type DragEvent, type RefObject } from 'react'
import { ImagePlus } from 'lucide-react'
import { Button } from './components/ui/button'
import { attachmentAccept, attachmentUrl, imageMarkdown, precheck, uploadImage } from './attachments'
import { store } from './store/hooks'
import { uuid7 } from './store/model'

// Uploads images for one issue and hands the markdown back to the field that asked.
// `insert` runs after the upload; the newest one is used so it sees whatever the user typed meanwhile.
export function useImageField(issueId: string, area: RefObject<HTMLTextAreaElement | null>, insert: (markdown: string, caret: number) => void) {
  const [busy, setBusy] = useState(false)
  const latest = useRef(insert)
  useEffect(() => { latest.current = insert })
  async function upload(files: readonly File[]) {
    if (!files.length || busy) return
    const caret = area.current?.selectionStart ?? Number.MAX_SAFE_INTEGER
    setBusy(true)
    const done: string[] = []
    let failure: string | undefined
    for (const file of files) {
      const result = await uploadImage(issueId, file)
      if ('markdown' in result) done.push(result.markdown)
      else failure ??= result.error
    }
    setBusy(false)
    if (failure) store.notify(failure)
    if (done.length) latest.current(done.join('\n'), caret)
  }
  return {
    busy,
    upload,
    bind: {
      onPaste(event: ClipboardEvent<HTMLTextAreaElement>) { const files = pastedFiles(event); if (files) void upload(files) },
      onDragOver: allowDrop,
      onDrop(event: DragEvent<HTMLTextAreaElement>) { const files = droppedFiles(event); if (files) void upload(files) },
    },
  }
}

// Image files from a paste or a drop. Claims the event so the browser does not also insert the file's name or open it.
function pastedFiles(event: ClipboardEvent<HTMLTextAreaElement>) {
  const files = [...event.clipboardData.files]
  if (!files.length) return undefined
  event.preventDefault()
  return files
}

function droppedFiles(event: DragEvent<HTMLTextAreaElement>) {
  const files = [...event.dataTransfer.files]
  if (!files.length) return undefined
  event.preventDefault()
  return files
}

function allowDrop(event: DragEvent<HTMLTextAreaElement>) {
  if (event.dataTransfer.types.includes('Files')) event.preventDefault()
}

// For a description written before its issue exists: the markdown goes in now with the file's final address,
// and the caller uploads the files held here once the issue is on the server.
export function useHeldImages(area: RefObject<HTMLTextAreaElement | null>, insert: (markdown: string, caret: number) => void) {
  const held = useRef(new Map<string, File>())
  function add(files: readonly File[]) {
    if (!files.length) return
    const caret = area.current?.selectionStart ?? Number.MAX_SAFE_INTEGER
    const done: string[] = []
    let failure: string | undefined
    for (const file of files) {
      const invalid = precheck(file)
      if (invalid) { failure ??= invalid; continue }
      const id = uuid7()
      held.current.set(id, file)
      done.push(imageMarkdown(file.name, attachmentUrl(id)))
    }
    if (failure) store.notify(failure)
    if (done.length) insert(done.join('\n'), caret)
  }
  return {
    // What the text still quotes; a file the person deleted from the text is left out.
    quoted: (text: string) => [...held.current].filter(([id]) => text.includes(attachmentUrl(id))),
    clear: () => held.current.clear(),
    add,
    bind: {
      onPaste(event: ClipboardEvent<HTMLTextAreaElement>) { const files = pastedFiles(event); if (files) add(files) },
      onDragOver: allowDrop,
      onDrop(event: DragEvent<HTMLTextAreaElement>) { const files = droppedFiles(event); if (files) add(files) },
    },
  }
}

export function AttachButton({ busy, onFiles }: { busy: boolean; onFiles: (files: File[]) => void }) {
  const input = useRef<HTMLInputElement>(null)
  return <>
    {/* Keep the textarea focused on desktop so a description edit is not committed by the click. */}
    <Button type="button" variant="ghost" size="sm" className="attach-button mobile-control" disabled={busy}
      onMouseDown={event => event.preventDefault()} onClick={() => input.current?.click()}>
      <ImagePlus />{busy ? '올리는 중' : '이미지 첨부'}
    </Button>
    <input ref={input} type="file" className="sr-only" tabIndex={-1} accept={attachmentAccept} multiple aria-label="이미지 파일 선택"
      onChange={event => {
        const files = [...(event.target.files ?? [])]
        event.target.value = ''
        onFiles(files)
      }} />
  </>
}
