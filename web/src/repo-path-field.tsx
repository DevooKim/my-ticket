import { useEffect, useId, useRef, useState, type ReactElement } from 'react'
import { Popover } from '@base-ui/react/popover'
import { ArrowUp, Check, Folder, GitBranch, Pencil, Search } from 'lucide-react'
import { api, ApiError } from './api'
import { Button } from './components/ui/button'
import type { components } from './generated/api'
import { Sheet, usePhone } from './issue-ui'
import { useNow } from './run-block'
import { runnerConnected } from './runs'
import { useStore } from './store/hooks'
import type { Row } from './store/model'

type Listing = components['schemas']['DirectoryListing']
const disconnected = '러너 연결 끊김 · 경로 직접 입력'

function FolderPicker({ runnerId, savedPath, trigger, onPick }: {
  runnerId: string; savedPath: string; trigger: ReactElement; onPick: (path: string) => void
}) {
  const phone = usePhone()
  const labelId = useId()
  const search = useRef<HTMLInputElement>(null)
  const [open, setOpen] = useState(false)
  const [path, setPath] = useState('')
  const [query, setQuery] = useState('')
  const [listing, setListing] = useState<Listing>()
  const [error, setError] = useState('')
  const label = '폴더 선택'

  useEffect(() => {
    if (!open) return
    let current = true
    const params = new URLSearchParams({ path })
    api('GET', `/api/runners/${encodeURIComponent(runnerId)}/directories?${params}`)
      .then(body => { if (current) setListing(body as Listing) })
      .catch((err: unknown) => {
        if (!current) return
        const status = err instanceof ApiError ? err.status : undefined
        setError(status === 423 ? '이 폴더는 macOS에서 접근을 허용해야 열 수 있습니다'
          : status === 503 ? disconnected : '폴더 목록을 불러올 수 없습니다')
      })
    return () => { current = false }
  }, [open, path, runnerId])

  function go(next: string) {
    setPath(next)
    setQuery('')
    setListing(undefined)
    setError('')
  }
  function setVisible(visible: boolean) {
    setOpen(visible)
    if (visible) {
      const separator = savedPath.replace(/\/+$/, '').lastIndexOf('/')
      go(separator < 0 ? '' : savedPath.slice(0, separator) || '/')
    }
  }
  const needle = query.trim().toLowerCase()
  const folders = listing?.folders?.filter(folder => folder.name.toLowerCase().includes(needle))
  const parent = listing?.parent
  const content = <>
    <label className="picker-search" htmlFor={labelId}><Search /><input ref={search} className="max-md:text-base!" id={labelId} aria-label="폴더 검색" placeholder="폴더 검색" autoComplete="off" value={query} onChange={event => setQuery(event.target.value)} onKeyDown={event => { if (event.key === 'Enter') event.preventDefault() }} /></label>
    {listing && <p title={listing.path} dir="ltr" className="truncate px-2 py-1 text-[13px] text-muted-foreground">{listing.path}</p>}
    <div className="picker-options" role="group" aria-label={label}>
      {parent && <button type="button" onClick={() => go(parent)}><ArrowUp />상위 폴더</button>}
      {listing?.git && <button type="button" onClick={() => { onPick(listing.path); setVisible(false) }}><Check />이 폴더 선택</button>}
      {listing && folders?.map(folder => <button type="button" key={folder.name} onClick={() => go(`${listing.path.replace(/\/$/, '')}/${folder.name}`)}><Folder /><span className="min-w-0 truncate" dir="auto">{folder.name}</span>{folder.git && <span className="ml-auto flex items-center gap-1 text-muted-foreground"><GitBranch /><span>Git</span></span>}</button>)}
      {folders?.length === 0 && <p className="p-2 text-muted-foreground">{query.trim() ? '검색 결과 없음' : '하위 폴더 없음'}</p>}
      {!listing && <p role="status" className="p-2 text-muted-foreground">{error || '불러오는 중'}</p>}
      {error && path && <button type="button" onClick={() => go('')}><Folder />홈 폴더</button>}
    </div>
    {listing?.truncated && <p className="p-2 text-muted-foreground">일부 폴더만 표시됩니다</p>}
  </>
  return phone ? <Sheet title={label} open={open} onOpenChange={setVisible} trigger={trigger} panelClass="picker-sheet">{content}</Sheet>
    : <Popover.Root open={open} onOpenChange={setVisible}>
      <Popover.Trigger render={trigger} />
      <Popover.Portal>
        <Popover.Positioner sideOffset={8} collisionPadding={12} className="z-50">
          <Popover.Popup aria-label={label} initialFocus={search} className="solid-popup bg-popover picker-popover">{content}</Popover.Popup>
        </Popover.Positioner>
      </Popover.Portal>
    </Popover.Root>
}

export function RepoPathField({ runner, path, savedPath, onChange }: { runner: Row; path: string; savedPath: string; onChange: (path: string) => void }) {
  const id = useId()
  const { online } = useStore()
  const now = useNow()
  const connected = runnerConnected(runner, now) && online
  const [manual, setManual] = useState(false)
  const input = useRef<HTMLInputElement>(null)
  useEffect(() => { if (manual) input.current?.focus() }, [manual])
  const name = String(runner.name)
  const label = `${name} 저장소 경로`
  const pick = (value: string) => { onChange(value); setManual(false) }
  return <div className="grid min-w-0 max-w-full gap-1">
    <label htmlFor={id}>{name}</label>
    <div className="flex min-w-0 items-center gap-2">
      {(!connected || manual) && <input ref={input} id={id} className="field path-field min-w-0 max-md:text-base!" name="path" aria-label={label} aria-describedby={!connected ? `${id}-status` : undefined} value={path} onChange={event => onChange(event.target.value)} autoComplete="off" spellCheck={false} required />}
      {connected && <FolderPicker runnerId={String(runner.id)} savedPath={savedPath} onPick={pick} trigger={manual
        ? <Button type="button" size="icon-lg" variant="outline" className="mobile-control" aria-label="폴더 선택" title="폴더 선택"><Folder /></Button>
        : <Button id={id} type="button" size="lg" variant="outline" className="path-field mobile-control min-w-0 justify-start max-md:w-auto" aria-label={label} title={path || '폴더 선택'}><Folder /><span className="truncate">{path || '폴더 선택'}</span></Button>} />}
      {connected && !manual && <Button type="button" size="icon-lg" variant="outline" className="mobile-control" aria-label="경로 직접 입력" title="경로 직접 입력" onClick={() => setManual(true)}><Pencil /></Button>}
    </div>
    {!connected && <p id={`${id}-status`} className="text-[13px] text-muted-foreground">{disconnected}</p>}
  </div>
}
