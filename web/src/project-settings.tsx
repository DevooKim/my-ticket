import { useEffect, useState, type FormEvent } from 'react'
import { Link } from '@tanstack/react-router'
import { Plus } from 'lucide-react'
import { api } from './api'
import { Button } from './components/ui/button'
import { Dot, colors, finishText } from './issue-ui'
import { projectKeyProblem } from './project-key'
import { RepoPathField } from './repo-path-field'
import { BotSettings, ConcurrencySetting } from './settings-bots'
import { finishWarnings } from './runs'
import { RunnerSettings, TokenSettings } from './settings-access'
import { NotificationSettings } from './settings-push'
import { store, useRows, useStore } from './store/hooks'
import { trustResults, trustText } from './repo-trust'
import { uuid7, type Project, type Row } from './store/model'

function ColorInput({ value, onChange }: { value: string; onChange: (value: string) => void }) {
  return <fieldset className="color-input"><legend>색</legend><div className="flex flex-wrap">
    {colors.map(([name, color]) => <label key={color} className="color-choice" title={name}>
      <input type="radio" name="color" value={color} checked={color === value} onChange={() => onChange(color)} aria-label={name} />
      <Dot color={color} />
    </label>)}
  </div></fieldset>
}

// What a project row holds when a field was never set.
const projectDefaults: Readonly<Record<string, unknown>> = {
  finish: 'review', test_cmd: null, deploy_cmd: null, push_after_merge: false, github_repo: null, merge_via: 'local', merge_method: 'merge',
}

// The repository a runner reads from the project's origin; it only suggests the field's value (SPEC §8.8).
function useOriginSuggestion(projectId: string | undefined, enabled: boolean): string {
  const [suggestion, setSuggestion] = useState('')
  useEffect(() => {
    if (!projectId || !enabled) return
    let current = true
    api('GET', `/api/projects/${projectId}/github-origin`)
      .then(body => { if (current && typeof body === 'object' && body !== null && 'repo' in body && typeof body.repo === 'string') setSuggestion(body.repo) })
      .catch(() => { /* no runner online: nothing to suggest */ })
    return () => { current = false }
  }, [projectId, enabled])
  return suggestion
}

function ProjectForm({ project }: { project?: Project }) {
  const projects = useRows('projects')
  const bots = useRows('bots')
  const [keyError, setKeyError] = useState<string>()
  const [color, setColor] = useState(String(project?.color ?? colors[0][1]))
  const [finish, setFinish] = useState(String(project?.finish ?? 'review'))
  const [testCmd, setTestCmd] = useState(String(project?.test_cmd ?? ''))
  const [deployCmd, setDeployCmd] = useState(String(project?.deploy_cmd ?? ''))
  const [mergeVia, setMergeVia] = useState(String(project?.merge_via ?? 'local'))
  const [mergeMethod, setMergeMethod] = useState(String(project?.merge_method ?? 'merge'))
  const [githubRepo, setGithubRepo] = useState(String(project?.github_repo ?? ''))
  const [busy, setBusy] = useState(false)
  const suggestion = useOriginSuggestion(project?.id, mergeVia === 'github')
  const warnings = finishWarnings(finish, testCmd, deployCmd, bots)
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const form = event.currentTarget
    const data = new FormData(form)
    const fields = {
      name: String(data.get('name')).trim(), key: String(data.get('key')).toUpperCase().trim(), color, finish,
      test_cmd: testCmd.trim() || null, deploy_cmd: deployCmd.trim() || null, push_after_merge: data.get('push_after_merge') === 'on',
      merge_via: mergeVia, merge_method: mergeMethod, github_repo: githubRepo.trim() || null,
    }
    const problem = projectKeyProblem(String(data.get('key')), projects, project?.id)
    setKeyError(problem)
    if (!fields.name || problem) return
    const patch = Object.fromEntries(Object.entries(fields).filter(([key, value]) => value !== (project?.[key] ?? projectDefaults[key])))
    setBusy(true)
    if (project) {
      if (Object.keys(patch).length) await store.request('project.update', { id: project.id, patch })
    } else if (await store.request('project.create', { id: uuid7(), ...fields })) {
      form.reset()
      setColor(colors[0][1])
      setFinish('review')
      setTestCmd('')
      setDeployCmd('')
      setMergeVia('local')
      setMergeMethod('merge')
      setGithubRepo('')
    }
    setBusy(false)
  }
  return <form onSubmit={submit} className="settings-form">
    <label>이름<input className="field" name="name" defaultValue={project?.name} required /></label>
    <label>키<input className="field key-field" name="key" defaultValue={project?.key} minLength={2} maxLength={5} pattern="[A-Za-z]{2,5}" autoCapitalize="characters" aria-invalid={keyError !== undefined} aria-describedby={keyError ? 'key-error' : undefined} onChange={() => setKeyError(undefined)} required /></label>
    {keyError && <p id="key-error" role="alert" className="w-full text-destructive">{keyError}</p>}
    <ColorInput value={color} onChange={setColor} />
    <label>완료 시<select className="field" name="finish" value={finish} onChange={event => setFinish(event.target.value)}>
      {[...finishText].map(([value, label]) => <option key={value} value={value}>{label}</option>)}
    </select></label>
    <label>테스트 명령<input className="field path-field" name="test_cmd" value={testCmd} onChange={event => setTestCmd(event.target.value)} autoComplete="off" spellCheck={false} /></label>
    <label>배포 명령<input className="field path-field" name="deploy_cmd" value={deployCmd} onChange={event => setDeployCmd(event.target.value)} autoComplete="off" spellCheck={false} /></label>
    <label className="check-label"><input type="checkbox" name="push_after_merge" defaultChecked={project?.push_after_merge === true} />머지 후 push</label>
    <label>머지<select className="field" name="merge_via" value={mergeVia} onChange={event => setMergeVia(event.target.value)}>
      <option value="local">로컬</option>
      <option value="github">GitHub PR</option>
    </select></label>
    {mergeVia === 'github' && <>
      <label>GitHub 저장소<input className="field path-field" name="github_repo" value={githubRepo} onChange={event => setGithubRepo(event.target.value)} placeholder="acme/web-app" pattern="[A-Za-z0-9][A-Za-z0-9_.\-]*/[A-Za-z0-9_.\-]+" autoComplete="off" spellCheck={false} required /></label>
      {suggestion && suggestion !== githubRepo.trim() && <Button type="button" size="lg" variant="outline" className="font-mono" title="origin" aria-label={`origin의 저장소 ${suggestion} 입력`} onClick={() => setGithubRepo(suggestion)}>{suggestion}</Button>}
      <label>머지 방식<select className="field" name="merge_method" value={mergeMethod} onChange={event => setMergeMethod(event.target.value)}>
        <option value="merge">머지 커밋</option>
        <option value="squash">스쿼시</option>
      </select></label>
    </>}
    {warnings.map(warning => <p key={warning} role="status" className="w-full text-status-ask">{warning}</p>)}
    <Button type="submit" size="lg" disabled={busy}>{project ? '저장' : '프로젝트 만들기'}</Button>
  </form>
}

function RepoTrust({ repo }: { repo: Row }) {
  const pending = typeof repo.trust_request === 'string'
  const results = trustResults(repo)
  return <div className="repo-trust">
    {pending
      ? <span className="text-muted-foreground" role="status">등록 중</span>
      : results?.map(item => <span key={item.ade} className={item.result === 'failed' ? 'text-destructive' : 'text-muted-foreground'}>{trustText(item)}</span>)}
    {/* A runner that never answers would otherwise leave no way to ask again. */}
    <Button type="button" size="lg" variant="outline" onClick={() => { void store.request('project.repo.trust', { id: repo.id }) }}>신뢰 등록</Button>
  </div>
}

function RepoForm({ projectId, runner, repo }: { projectId: string; runner: Row; repo?: Row }) {
  const [busy, setBusy] = useState(false)
  const [path, setPath] = useState(String(repo?.path ?? ''))
  const [trust, setTrust] = useState(true)
  async function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const value = new FormData(event.currentTarget).get('path')?.toString().trim() ?? path
    if (!value || value === repo?.path) return
    setBusy(true)
    await store.request('project.repo.set', { id: repo?.id ?? uuid7(), project_id: projectId, runner_id: runner.id, path: value, ...(trust && { trust: true }) })
    setBusy(false)
  }
  return <div className="grid gap-2">
    <form onSubmit={save} className="settings-form">
      <RepoPathField runner={runner} path={path} savedPath={String(repo?.path ?? '')} onChange={setPath} />
      <label className="check-label"><input type="checkbox" checked={trust} onChange={event => setTrust(event.target.checked)} />ADE에서 신뢰함으로 등록</label>
      <Button type="submit" size="lg" variant="outline" disabled={busy || !path.trim()}>저장</Button>
      {repo && <Button type="button" size="lg" variant="ghost" disabled={busy} onClick={() => { void store.request('project.repo.remove', { id: repo.id }) }}>삭제</Button>}
    </form>
    {repo && <RepoTrust repo={repo} />}
  </div>
}

function LabelForm({ label }: { label?: Row }) {
  const [color, setColor] = useState(String(label?.color ?? colors[0][1]))
  const [busy, setBusy] = useState(false)
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const form = event.currentTarget
    const name = String(new FormData(form).get('name')).trim()
    if (!name || busy) return
    setBusy(true)
    if (!label) {
      if (await store.request('label.create', { id: uuid7(), name, color })) form.reset()
    } else {
      const patch = { ...(name !== label.name ? { name } : {}), ...(color !== label.color ? { color } : {}) }
      if (Object.keys(patch).length) await store.request('label.update', { id: label.id, patch })
    }
    setBusy(false)
  }
  return <form onSubmit={submit} className="settings-form">
    <label>이름<input className="field" name="name" defaultValue={String(label?.name ?? '')} required /></label>
    <ColorInput value={color} onChange={setColor} />
    <Button type="submit" size="lg" variant={label ? 'outline' : 'default'} disabled={busy}>{label ? '저장' : '라벨 만들기'}</Button>
    {label && <Button type="button" size="lg" variant="ghost" disabled={busy} onClick={() => { void store.request('label.delete', { id: label.id }) }}>삭제</Button>}
  </form>
}

export function Settings({ projectId }: { projectId?: string }) {
  const projects = useRows('projects')
  const repos = useRows('project_repos')
  const runners = useRows('runners')
  const labels = useRows('labels')
  const { pending, online } = useStore()
  const [loggingOut, setLoggingOut] = useState(false)
  const project = projects.find(item => item.id === projectId)
  return <div className="settings-stack">
    <section className="glass-panel settings-section">
      <h2>프로젝트</h2>
      <nav aria-label="프로젝트 설정" className="flex flex-wrap items-center gap-2">
        <Link to="/settings" activeOptions={{ exact: true }} className="settings-link"><Plus />새 프로젝트</Link>
        {projects.map(item => <Link key={item.id} to="/settings/$projectId" params={{ projectId: item.id }} className="settings-link"><Dot color={item.color} />{item.name}</Link>)}
      </nav>
      <ProjectForm key={JSON.stringify([project?.id, project?.name, project?.key, project?.color, project?.finish, project?.test_cmd, project?.deploy_cmd, project?.push_after_merge, project?.github_repo, project?.merge_via, project?.merge_method])} project={project} />
      {project && <div className="grid gap-3 border-t border-hair pt-4">
        <h3>저장소 경로</h3>
        {!runners.length && <p className="text-muted-foreground">러너 없음</p>}
        {repos.some(row => row.project_id === project.id) && <p className="text-muted-foreground">경로를 삭제해도 ADE의 신뢰는 그대로 남습니다.</p>}
        {runners.map(runner => {
          const repo = repos.find(row => row.project_id === project.id && row.runner_id === runner.id)
          return <RepoForm key={JSON.stringify([project.id, runner.id, repo?.path])} projectId={project.id} runner={runner} repo={repo} />
        })}
      </div>}
    </section>
    <BotSettings />
    <RunnerSettings />
    <TokenSettings />
    <ConcurrencySetting />
    <NotificationSettings />
    <section className="glass-panel settings-section">
      <h2>라벨</h2>
      <LabelForm />
      {labels.map(label => <div key={String(label.id)} className="border-t border-hair pt-4"><LabelForm key={JSON.stringify([label.name, label.color])} label={label} /></div>)}
    </section>
    <section className="glass-panel settings-section">
      <h2>로그아웃</h2>
      {pending > 0 && <p className="text-muted-foreground" role="status">전송 대기 {pending}개</p>}
      {!online && <p className="text-muted-foreground">다시 연결 중</p>}
      <Button type="button" variant="outline" size="lg" disabled={loggingOut || pending > 0} className="justify-self-start" onClick={async () => {
        setLoggingOut(true)
        await store.logout()
        setLoggingOut(false)
      }}>로그아웃</Button>
    </section>
  </div>
}
