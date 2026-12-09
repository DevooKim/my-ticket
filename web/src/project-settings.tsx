import { useEffect, useState, type FormEvent, type ReactElement, type ReactNode } from 'react'
import { Link, useNavigate } from '@tanstack/react-router'
import { Switch } from '@base-ui/react/switch'
import { ChevronRight, Plus, TriangleAlert } from 'lucide-react'
import { api } from './api'
import { Button } from './components/ui/button'
import { Confirm } from './confirm'
import { Dot, Sheet, colors } from './issue-ui'
import { projectKeyProblem } from './project-key'
import { RepoPathField } from './repo-path-field'
import { trustResults, trustSummary } from './repo-trust'
import { useNow } from './run-block'
import { finishWarnings, runnerConnected, runnerState, runnerStateText } from './runs'
import { projectSummary } from './finish-steps'
import { SetupList } from './settings'
import { currentAccount } from './account'
import { LabelSettings } from './settings-labels'
import { AreaHead, Group, RowMenu } from './settings-ui'
import { store, useRows, useStore } from './store/hooks'
import { live, myRunSettings, runDefaults, uuid7, type Project, type Row } from './store/model'

const keyLabel = '키 · 영문 대문자 2~5자'

function ColorInput({ value, onChange, disabled = false }: { value: string; onChange: (value: string) => void; disabled?: boolean }) {
  return <fieldset className="set-field" disabled={disabled}><legend>색</legend><div className="flex flex-wrap">
    {colors.map(([name, color]) => <label key={color} className="color-choice" title={name}>
      <input type="radio" name="color" value={color} checked={color === value} onChange={() => onChange(color)} aria-label={name} />
      <Dot color={color} />
    </label>)}
  </div></fieldset>
}

// What a project row holds when a field was never set.
const projectDefaults: Readonly<Record<string, unknown>> = { default_branch: 'main', github_repo: null, merge_via: 'local', merge_method: 'merge', instructions: '' }
const saved = (row: Row | undefined, defaults: Readonly<Record<string, unknown>>, key: string) => row?.[key] ?? defaults[key] ?? null
// Only the fields that differ from the row go to the server, so a group never overwrites another group's fields.
const changes = (row: Row | undefined, defaults: Readonly<Record<string, unknown>>, fields: Record<string, unknown>) =>
  Object.fromEntries(Object.entries(fields).filter(([key, value]) => value !== saved(row, defaults, key)))

// The account's own run settings for a project, or nothing when it set none (SPEC §6.1).
export function useRunSettings(projectId: string): Row | undefined {
  return myRunSettings(useRows('run_settings'), projectId, currentAccount())
}

// The repository a runner reads from the project's origin; it only suggests the field's value (SPEC §8.8).
function useOriginSuggestion(projectId: string, enabled: boolean): string {
  const [suggestion, setSuggestion] = useState('')
  useEffect(() => {
    if (!enabled) return
    let current = true
    api('GET', `/api/projects/${projectId}/github-origin`)
      .then(body => { if (current && typeof body === 'object' && body !== null && 'repo' in body && typeof body.repo === 'string') setSuggestion(body.repo) })
      .catch(() => { /* no runner online: nothing to suggest */ })
    return () => { current = false }
  }, [projectId, enabled])
  return suggestion
}

const repoPath = (repos: readonly Row[], projectId: string) => repos.filter(repo => repo.project_id === projectId && typeof repo.path === 'string' && repo.path !== '').map(repo => String(repo.path))

function NeedsRepo() {
  return <span className="set-badge" data-tone="ask"><TriangleAlert />저장소 연결 필요</span>
}

function ProjectRow({ project, paths, settings }: { project: Project; paths: readonly string[]; settings: Row | undefined }) {
  return <Link to="/settings/projects/$projectId" params={{ projectId: project.id }} className="set-row set-link">
    <Dot color={project.color} />
    <div className="set-grow">
      <span className="truncate">{project.name} <span className="issue-key">{project.key}</span></span>
      <span className="set-sub">{projectSummary(project, settings)}</span>
    </div>
    {project.archived_at == null && (paths.length ? <span className="set-path max-md:hidden" title={paths.join("\n")}><bdi dir="ltr">{paths[0]}</bdi></span> : <NeedsRepo />)}
    <ChevronRight className="text-faint" />
  </Link>
}

// Name, key and color only; everything else is set on the project's own screen, where creating leads.
export function NewProject({ requested = false, to = '/settings/projects/$projectId', trigger = <Button type="button" className="mobile-control"><Plus />새 프로젝트</Button> }: {
  requested?: boolean; to?: '/settings/projects/$projectId' | '/projects/$projectId/settings'; trigger?: ReactElement
}) {
  const projects = useRows('projects')
  const navigate = useNavigate()
  const [open, setOpen] = useState(false)
  const [name, setName] = useState('')
  const [key, setKey] = useState('')
  const [color, setColor] = useState<string>(colors[0][1])
  const [problem, setProblem] = useState<string>()
  const [busy, setBusy] = useState(false)
  useEffect(() => {
    // Drop ?new from the address first, so closing the sheet does not land on a URL that opens it again.
    if (requested) void navigate({ to: '/settings/projects', search: {}, replace: true }).then(() => setOpen(true))
  }, [requested, navigate])
  const change = (next: boolean) => {
    setOpen(next)
    if (!next) { setName(''); setKey(''); setColor(colors[0][1]); setProblem(undefined) }
  }
  async function create(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const issue = projectKeyProblem(key, projects)
    setProblem(issue)
    if (!name.trim() || issue || busy) return
    const id = uuid7()
    setBusy(true)
    const ok = await store.request('project.create', { id, name: name.trim(), key: key.trim().toUpperCase(), color })
    setBusy(false)
    // Replace the sheet's own history entry, so back from the new project returns to the list.
    if (ok) {
      await navigate({ to, params: { projectId: id }, replace: true })
      change(false)
    }
  }
  return <Sheet title="새 프로젝트" open={open} onOpenChange={change} trigger={trigger}>
    <form onSubmit={create} className="grid gap-3" noValidate>
      <label className="set-field">이름<input className="field" value={name} onChange={event => setName(event.target.value)} autoComplete="off" autoFocus /></label>
      <label className="set-field">{keyLabel}<input className="field key-field" value={key} maxLength={5} autoCapitalize="characters" autoComplete="off" spellCheck={false}
        aria-invalid={problem !== undefined} aria-describedby={problem ? 'new-key-error' : undefined} onChange={event => { setKey(event.target.value); setProblem(undefined) }} /></label>
      {problem && <p id="new-key-error" role="alert" className="text-destructive">{problem}</p>}
      <ColorInput value={color} onChange={setColor} />
      <div className="flex justify-end gap-2">
        <Button type="button" variant="outline" className="mobile-control" onClick={() => change(false)}>취소</Button>
        <Button type="submit" className="mobile-control" disabled={busy || !name.trim() || !key.trim()}>프로젝트 만들기</Button>
      </div>
    </form>
  </Sheet>
}

export function ProjectList({ requested = false }: { requested?: boolean }) {
  const projects = useRows('projects')
  const repos = useRows('project_repos')
  const runSettings = useRows('run_settings')
  const settingsOf = (project: Project) => myRunSettings(runSettings, project.id, currentAccount())
  const active = projects.filter(project => project.archived_at == null)
  const archived = projects.filter(project => project.archived_at != null)
  return <div className="settings-stack">
    <SetupList className="set-desktop" />
    <AreaHead title="프로젝트"><NewProject requested={requested} /></AreaHead>
    <Group>
      {active.map(project => <ProjectRow key={project.id} project={project} paths={repoPath(repos, project.id)} settings={settingsOf(project)} />)}
      {!active.length && <p className="set-row text-muted-foreground">프로젝트 없음</p>}
    </Group>
    {archived.length > 0 && <Group title="보관한 프로젝트">
      {archived.map(project => <ProjectRow key={project.id} project={project} paths={[]} settings={settingsOf(project)} />)}
    </Group>}
  </div>
}

function RepoTrustLine({ repo }: { repo: Row }) {
  if (typeof repo.trust_request === 'string') return <span className="set-sub" role="status">폴더 신뢰 등록 중</span>
  const results = trustResults(repo)
  if (!results?.length) return null
  const { text, failed } = trustSummary(results)
  return <span className="set-sub" data-failed={failed || undefined}>{text}
    {/* A runner that never answers, or a config it could not edit, would otherwise leave no way to ask again. */}
    {failed && <Button type="button" variant="link" className="set-inline-action" onClick={() => { void store.request('project.repo.trust', { id: repo.id }) }}>다시 등록</Button>}
  </span>
}

// The runner looked for the project's default branch in this repository (SPEC §8.4). Only a missing one is said;
// an answer about another branch is stale until the runner checks again.
function RepoBranchLine({ repo, branch }: { repo: Row; branch: string }) {
  if (repo.branch_found !== false || repo.branch_checked !== branch) return null
  return <span className="set-sub" data-failed>기본 브랜치 {branch} 없음</span>
}

function RepoRow({ runner, repo, path, branch, onChange }: { runner: Row; repo?: Row; path: string; branch: string; onChange: (path: string) => void }) {
  const now = useNow()
  const { online } = useStore()
  const [confirm, setConfirm] = useState(false)
  const state = runnerState(runner, now)
  const connected = runnerConnected(runner, now) && online
  const trust = repo ? <RepoTrustLine repo={repo} /> : null
  return <div className="set-row set-wrap">
    <span className="led" data-on={state === 'connected' || undefined} data-state={state} aria-hidden="true" />
    <div className="set-grow set-repo-name">
      <span className="truncate">{String(runner.name)}</span>
      {trust ?? <span className="set-sub">{connected ? runnerStateText[state] : `${runnerStateText[state]} · 경로 직접 입력`}</span>}
      {repo && <RepoBranchLine repo={repo} branch={branch} />}
    </div>
    <div className="set-repo-path">
      <RepoPathField runner={runner} path={path} savedPath={String(repo?.path ?? '')} onChange={onChange} />
      {repo ? <RowMenu label={`${String(runner.name)} 저장소 메뉴`} items={[{ label: '경로 삭제', destructive: true, onSelect: () => setConfirm(true) }]} /> : <span className="set-menu-slot" />}
    </div>
    {repo && <Confirm title="저장소 경로를 삭제할까요?" confirmLabel="삭제" open={confirm} onOpenChange={setConfirm} onConfirm={() => { void store.request('project.repo.remove', { id: repo.id }) }}>
      <p className="font-mono text-[13px] text-muted-foreground break-all">{String(repo.path)}</p>
      <p className="text-muted-foreground">경로를 삭제해도 ADE의 신뢰는 그대로 남습니다.</p>
    </Confirm>}
  </div>
}

// One finish step: its number, its name and what sets it (SPEC §10.2).
function StepRow({ n, name, hint, children }: { n: number; name: string; hint?: string; children: ReactNode }) {
  return <div className="set-row set-finish-step">
    <span className="set-step" aria-hidden="true">{n}</span>
    <span className="set-finish-name">{name}</span>
    <div className="set-grow">{children}{hint && <span className="set-sub">{hint}</span>}</div>
  </div>
}

const approveChoices = [['on', '확인함에서 승인'], ['off', '승인 없이 진행']] as const
const methodNames = { merge: '머지 커밋', squash: '스쿼시' } as const

// "내 실행 설정": what my runners do in this project, mine alone (SPEC §10.2). One row per runner of mine,
// then the finish steps in the order the runner takes them. Saving a path also registers the folder as
// trusted with the runner's ADEs (SPEC §8.4); one save sends both.
function RunGroup({ project, runners, repos, settings }: { project: Project; runners: readonly Row[]; repos: readonly Row[]; settings: Row | undefined }) {
  const bots = useRows('bots')
  const repoOf = (runner: Row) => repos.find(repo => repo.project_id === project.id && repo.runner_id === runner.id)
  const [paths, setPaths] = useState<Record<string, string>>(() => Object.fromEntries(runners.map(runner => [String(runner.id), String(repoOf(runner)?.path ?? '')])))
  const [approve, setApprove] = useState(saved(settings, runDefaults, 'approve') !== false)
  const [testCmd, setTestCmd] = useState(String(settings?.test_cmd ?? ''))
  const [deployCmd, setDeployCmd] = useState(String(settings?.deploy_cmd ?? ''))
  const [push, setPush] = useState(settings?.push_after_merge === true)
  const [busy, setBusy] = useState(false)
  const edits = runners.filter(runner => {
    const value = (paths[String(runner.id)] ?? '').trim()
    return value !== '' && value !== (repoOf(runner)?.path ?? '')
  })
  const patch = changes(settings, runDefaults, { approve, test_cmd: testCmd.trim() || null, deploy_cmd: deployCmd.trim() || null, push_after_merge: push })
  const github = project.merge_via === 'github'
  const branch = String(saved(project, projectDefaults, 'default_branch'))
  const method = project.merge_method === 'squash' ? 'squash' : 'merge'
  // A local squash says so; a merge commit is the plain local merge.
  const merge = github ? `GitHub PR · ${methodNames[method]}` : ['로컬', branch, method === 'squash' ? methodNames.squash : ''].filter(Boolean).join(' · ')
  // While runs wait for approval the runner does not test them; a scope `deploy` bot still tests what it merges.
  const deployBot = bots.some(bot => bot.enabled !== false && bot.scope === 'deploy')
  const testHint = !approve ? '비우면 건너뜁니다' : deployBot ? '승인받을 때는 배포까지 봇만 실행합니다' : '승인 없이 진행할 때만 실행합니다'
  async function save() {
    setBusy(true)
    for (const runner of edits) {
      const repo = repoOf(runner)
      await store.request('project.repo.set', { id: repo?.id ?? uuid7(), project_id: project.id, runner_id: runner.id, path: (paths[String(runner.id)] ?? '').trim(), trust: true })
    }
    if (Object.keys(patch).length > 0) await store.request('run_setting.set', { project_id: project.id, patch })
    setBusy(false)
  }
  const linked = repoPath(repos, project.id).length > 0
  let n = 0
  return <Group title="내 실행 설정" extra={<>
    <span className="set-card-note">내 러너에만 적용됩니다</span>
    {!linked && <NeedsRepo />}
  </>} dirty={edits.length > 0 || Object.keys(patch).length > 0} busy={busy} onSave={save}>
    {runners.map(runner => <RepoRow key={String(runner.id)} runner={runner} repo={repoOf(runner)} path={paths[String(runner.id)] ?? ''} branch={branch}
      onChange={value => setPaths(current => ({ ...current, [String(runner.id)]: value }))} />)}
    {!runners.length && <div className="set-row"><span className="set-grow text-muted-foreground">러너 없음</span><Button variant="outline" className="mobile-control" render={<Link to="/settings/runners" />} nativeButton={false}>러너 추가</Button></div>}
    <div className="set-finish set-divide" role="group" aria-label="완료 단계">
      <div className="set-row set-label"><span>완료 단계</span><span className="set-card-note">봇이 끝내면 내 러너가 차례로 실행합니다</span></div>
      <StepRow n={++n} name="테스트" hint={testHint}>
        <input className="field path-field" aria-label="테스트 명령" value={testCmd} onChange={event => setTestCmd(event.target.value)} autoComplete="off" spellCheck={false} />
      </StepRow>
      <StepRow n={++n} name="승인">
        <Segmented label="승인" value={approve ? 'on' : 'off'} choices={approveChoices} onChange={value => setApprove(value === 'on')} />
      </StepRow>
      <StepRow n={++n} name="머지" hint="공통 설정"><span>{merge}</span></StepRow>
      {/* Pushing after a merge only applies to local merges; a GitHub PR is merged on GitHub. */}
      {!github && <StepRow n={++n} name="push">
        <label className="switch-row set-finish-switch">
          <Switch.Root className="switch" checked={push} onCheckedChange={setPush}><Switch.Thumb className="switch-thumb" /></Switch.Root>
          <span>머지 후 push</span>
        </label>
      </StepRow>}
      <StepRow n={++n} name="배포" hint="비우면 배포하지 않습니다">
        <input className="field path-field" aria-label="배포 명령" value={deployCmd} onChange={event => setDeployCmd(event.target.value)} autoComplete="off" spellCheck={false} />
      </StepRow>
    </div>
    {finishWarnings(approve, testCmd, bots).map(warning => <p key={warning} role="status" className="set-row text-status-ask">{warning}</p>)}
  </Group>
}

function Segmented<T extends string>({ label, value, choices, onChange, disabled = false }: {
  label: string; value: T; choices: readonly (readonly [T, string])[]; onChange: (value: T) => void; disabled?: boolean
}) {
  return <span className="segmented" role="group" aria-label={label} aria-disabled={disabled || undefined}>
    {choices.map(([id, text]) => <button key={id} type="button" aria-pressed={value === id} disabled={disabled} onClick={() => onChange(id)}>{text}</button>)}
  </span>
}

// "공통": what every member shares and only the owner changes (SPEC §10.2). Members see the same fields locked.
function CommonGroup({ project, owner, shared }: { project: Project; owner: boolean; shared: boolean }) {
  const projects = useRows('projects')
  const [name, setName] = useState(project.name)
  const [key, setKey] = useState(project.key)
  const [color, setColor] = useState(String(project.color ?? colors[0][1]))
  const [branch, setBranch] = useState(String(saved(project, projectDefaults, 'default_branch')))
  const [via, setVia] = useState<'local' | 'github'>(project.merge_via === 'github' ? 'github' : 'local')
  const [repo, setRepo] = useState(String(project.github_repo ?? ''))
  const [method, setMethod] = useState<'merge' | 'squash'>(project.merge_method === 'squash' ? 'squash' : 'merge')
  const [instructions, setInstructions] = useState(String(saved(project, projectDefaults, 'instructions')))
  const [problem, setProblem] = useState<string>()
  const [busy, setBusy] = useState(false)
  const suggestion = useOriginSuggestion(project.id, owner && via === 'github')
  const patch = changes(project, projectDefaults, {
    name: name.trim(), key: key.trim().toUpperCase(), color, default_branch: branch.trim(),
    merge_via: via, github_repo: repo.trim() || null, merge_method: method, instructions: instructions.trim(),
  })
  const repoProblem = via === 'github' && !/^[A-Za-z0-9][A-Za-z0-9_.-]*\/[A-Za-z0-9_.-]+$/.test(repo.trim())
  const ready = name.trim() !== '' && branch.trim() !== '' && !repoProblem
  async function save() {
    const issue = projectKeyProblem(key, projects, project.id)
    setProblem(issue)
    if (!ready || issue) return
    setBusy(true)
    await store.request('project.update', { id: project.id, patch })
    setBusy(false)
  }
  const locked = !owner
  const fields = <div className="set-fields">
    <label className="set-field">이름<input className="field" value={name} disabled={locked} onChange={event => setName(event.target.value)} autoComplete="off" /></label>
    <label className="set-field">{keyLabel}<input className="field key-field" value={key} disabled={locked} maxLength={5} autoCapitalize="characters" autoComplete="off" spellCheck={false}
      aria-invalid={problem !== undefined} aria-describedby={problem ? 'key-error' : undefined} onChange={event => { setKey(event.target.value); setProblem(undefined) }} /></label>
    <ColorInput value={color} onChange={setColor} disabled={locked} />
    <label className="set-field">기본 브랜치<input className="field path-field" value={branch} disabled={locked} onChange={event => setBranch(event.target.value)} autoComplete="off" autoCapitalize="none" spellCheck={false} /></label>
    {problem && <p id="key-error" role="alert" className="text-destructive set-span">{problem}</p>}
    <div className="set-field set-span"><span>머지</span><Segmented label="머지" value={via} choices={[['local', '로컬'], ['github', 'GitHub PR']]} onChange={setVia} disabled={locked} />
      {/* Each member's bots merge in that member's own clone (SPEC §8.8). */}
      {shared && via === 'local' && <span className="set-sub">로컬 머지는 봇을 실행한 사람의 Mac에만 합쳐집니다</span>}
    </div>
    {/* Both paths merge the way chosen here; a sub-issue goes back into its parent with a merge commit (SPEC §8.6). */}
    <div className="set-field"><span>머지 방식</span><Segmented label="머지 방식" value={method} choices={[['merge', '머지 커밋'], ['squash', '스쿼시']]} onChange={setMethod} disabled={locked} /></div>
    <label className="set-field set-span">지침<textarea className="field detail-text" rows={4} value={instructions} disabled={locked} onChange={event => setInstructions(event.target.value)} placeholder="이 프로젝트의 모든 봇에게 전하는 말" /></label>
    {via === 'github' && <label className="set-field set-span">GitHub 저장소<span className="flex flex-wrap items-center gap-2">
      <input className="field path-field" value={repo} disabled={locked} onChange={event => setRepo(event.target.value)} placeholder="acme/web-app" autoComplete="off" spellCheck={false} aria-invalid={repo.trim() !== '' && repoProblem} />
      {owner && suggestion && suggestion !== repo.trim() && <Button type="button" variant="outline" className="mobile-control font-mono" title="origin" aria-label={`origin의 저장소 ${suggestion} 입력`} onClick={() => setRepo(suggestion)}>{suggestion}</Button>}
    </span></label>}
  </div>
  const extra = <span className="set-card-note">소유자만 바꿀 수 있습니다</span>
  if (locked) return <Group title="공통" extra={extra}>{fields}</Group>
  return <Group title="공통" extra={extra} dirty={Object.keys(patch).length > 0 && ready} busy={busy} onSave={save}>{fields}</Group>
}

function ArchiveGroup({ project }: { project: Project }) {
  const [confirm, setConfirm] = useState(false)
  if (project.archived_at != null) return <Group>
    <div className="set-row">
      <div className="set-grow"><span>보관한 프로젝트</span><span className="set-sub">목록에서 숨겨져 있습니다.</span></div>
      <Button type="button" variant="outline" className="mobile-control" onClick={() => { void store.request('project.unarchive', { id: project.id }) }}>복원</Button>
    </div>
  </Group>
  return <Group className="set-danger">
    <div className="set-row">
      <div className="set-grow"><span>프로젝트 보관</span><span className="set-sub">목록에서 숨깁니다. 이슈는 남습니다.</span></div>
      <Button type="button" variant="destructive" className="mobile-control" onClick={() => setConfirm(true)}>보관</Button>
    </div>
    <Confirm title="프로젝트를 보관할까요?" confirmLabel="보관" open={confirm} onOpenChange={setConfirm} onConfirm={() => { void store.request('project.archive', { id: project.id }) }}>
      <p className="text-muted-foreground"><span className="font-medium">{project.name}</span> · 목록에서 숨깁니다. 이슈는 남습니다.</p>
    </Confirm>
  </Group>
}

// Members, then my run settings, then what all members share (SPEC §10.2 "프로젝트 멤버").
export function ProjectSettings({ projectId, inProject = false }: { projectId: string; inProject?: boolean }) {
  const project = useRows('projects').find(item => item.id === projectId)
  const runners = useRows('runners')
  const repos = useRows('project_repos')
  const members = useRows('project_members').filter(member => member.project_id === projectId && live(member))
  const settings = useRunSettings(projectId)
  const list = inProject ? '/projects' : '/settings/projects'
  if (!project) return <div className="settings-stack"><p className="text-muted-foreground">대상을 찾을 수 없습니다</p><Link to={list} className="settings-back">프로젝트</Link></div>
  const account = currentAccount()
  const owner = project.owner_id === account
  // The server allows both owners and members to manage project labels.
  const canEditLabels = members.some(member => member.actor_id === account && (member.role === 'owner' || member.role === 'member'))
  // Each group remounts only when its own saved fields change, so saving one keeps another's unsaved edits.
  const own = (row: Row | undefined, ...keys: string[]) => JSON.stringify(keys.map(key => row?.[key] ?? null))
  const repoKey = JSON.stringify(runners.map(runner => [runner.id, repos.find(repo => repo.project_id === project.id && repo.runner_id === runner.id)?.path ?? null]))
  return <div className="settings-stack">
    <nav aria-label="위치" className="set-crumb set-desktop">{inProject ? <Link to="/projects/$projectId" params={{ projectId }}>프로젝트</Link> : <Link to={list}>프로젝트</Link>}<ChevronRight /><span>{inProject ? '프로젝트 설정' : project.name}</span></nav>
    <RunGroup key={repoKey + own(settings, 'approve', 'test_cmd', 'deploy_cmd', 'push_after_merge')} project={project} runners={runners} repos={repos} settings={settings} />
    <CommonGroup key={own(project, 'name', 'key', 'color', 'default_branch', 'merge_via', 'github_repo', 'merge_method') + String(owner)} project={project} owner={owner} shared={members.length > 1} />
    <LabelSettings key={projectId} project={project} locked={!canEditLabels} />
    {owner && <ArchiveGroup project={project} />}
  </div>
}
