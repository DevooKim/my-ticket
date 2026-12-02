import { Fragment, useMemo, useRef, useState } from 'react'
import { Link } from '@tanstack/react-router'
import { Search } from 'lucide-react'
import { Button } from './components/ui/button'
import { ProjectName, StatusIcon } from './issue-ui'
import { readRecent } from './recent'
import { buildIndex, ranges, search, terms, type Hit, type Range } from './search'
import { useIssues, useRows } from './store/hooks'
import { issueNumber, issueRef, type Issue, type Project } from './store/model'

const pageSize = 50
const sourceLabel = { description: '설명', comment: '댓글' }

function Marked({ text, found }: { text: string; found: readonly Range[] }) {
  const parts: React.ReactNode[] = []
  let at = 0
  for (const [from, to] of found) {
    if (from > at) parts.push(text.slice(at, from))
    parts.push(<mark key={from}>{text.slice(from, to)}</mark>)
    at = to
  }
  parts.push(text.slice(at))
  return <>{parts.map((part, index) => <Fragment key={index}>{part}</Fragment>)}</>
}

function Row({ issue, project, hit, list }: { issue: Issue; project?: Project; hit?: Hit; list: readonly string[] }) {
  return <li>
    <Link className="search-row" to="/issue/$ref" params={{ ref: issueRef(issue, project) }} data-closed={hit?.closed || undefined}>
      <StatusIcon status={issue.status} />
      <span className="issue-key">{issueNumber(issue, project)}</span>
      <span className="issue-title"><Marked text={issue.title} found={ranges(issue.title, list)} /></span>
      {project && <span className="issue-project"><ProjectName project={project} /></span>}
      {hit?.snippet && <span className="search-snippet"><b>{sourceLabel[hit.snippet.source]}</b><Marked text={hit.snippet.text} found={hit.snippet.ranges} /></span>}
    </Link>
  </li>
}

export function SearchPage() {
  const issues = useIssues()
  const projects = useRows('projects')
  const comments = useRows('comments')
  const [text, setText] = useState('')
  // While a Hangul syllable is still being composed the text changes on every jamo; results follow only finished text.
  const [query, setQuery] = useState('')
  const composing = useRef(false)
  const [hideClosed, setHideClosed] = useState(false)
  const [shown, setShown] = useState(pageSize)
  const [recent] = useState(readRecent)
  const index = useMemo(() => buildIndex(issues, comments, projects), [issues, comments, projects])
  const projectMap = useMemo(() => new Map(projects.map(project => [project.id, project])), [projects])
  const hits = useMemo(() => search(index, query, { hideClosed }), [index, query, hideClosed])
  const list = useMemo(() => terms(query), [query])
  const recents = useMemo(() => recent.flatMap(id => issues.find(issue => issue.id === id) ?? []), [recent, issues])
  const commit = (value: string) => { setQuery(value); setShown(pageSize) }
  return <div className="search-page">
    <div className="search-controls">
      <label className="search-field field"><Search />
        <input type="search" autoFocus autoComplete="off" enterKeyHint="search" aria-label="이슈 검색" placeholder="번호, 제목, 설명, 댓글" value={text}
          onChange={event => { setText(event.target.value); if (!composing.current && !(event.nativeEvent instanceof InputEvent && event.nativeEvent.isComposing)) commit(event.target.value) }}
          onCompositionStart={() => { composing.current = true }}
          onCompositionEnd={event => { composing.current = false; commit(event.currentTarget.value) }} />
      </label>
      <Button variant="outline" className="mobile-control search-toggle" aria-pressed={hideClosed} onClick={() => setHideClosed(!hideClosed)}>완료·취소 숨기기</Button>
    </div>
    {list.length === 0
      ? recents.length > 0 && <section aria-label="최근 본 이슈">
        <h2 className="group-heading">최근 본 이슈</h2>
        <ul className="glass-panel list-panel search-list">{recents.map(issue => <Row key={issue.id} issue={issue} project={projectMap.get(issue.project_id)} list={list} />)}</ul>
      </section>
      : <section aria-label="검색 결과" aria-live="polite">
        <h2 className="group-heading">결과<span className="font-mono text-faint">{hits.length}</span></h2>
        {hits.length === 0 ? <p className="p-4 text-muted-foreground">검색 결과 없음</p>
          : <ul className="glass-panel list-panel search-list">{hits.slice(0, shown).map(hit => <Row key={hit.issue.id} issue={hit.issue} project={projectMap.get(hit.issue.project_id)} hit={hit} list={list} />)}</ul>}
        {hits.length > shown && <button type="button" className="search-more" onClick={() => setShown(shown + pageSize)}>더 보기</button>}
      </section>}
  </div>
}
