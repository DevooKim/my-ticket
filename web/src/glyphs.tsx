import type { Status } from './store/model'

// The 16px state glyphs of the approved mockup (SPEC §10.5): one ring, one mark inside.
const ring = <circle cx="8" cy="8" r="6" fill="none" stroke="currentColor" strokeWidth="1.5" />
const mark = { stroke: 'currentColor', strokeWidth: 1.5, strokeLinecap: 'round' as const }

function Glyph({ tone, children }: { tone: string; children: React.ReactNode }) {
  return <svg className={`status-glyph ${tone}`} viewBox="0 0 16 16" aria-hidden="true">{children}</svg>
}

export const BacklogGlyph = () => <Glyph tone="text-faint"><circle cx="8" cy="8" r="6" fill="none" stroke="currentColor" strokeWidth="1.5" strokeDasharray="2.4 2.4" /></Glyph>
export const TodoGlyph = () => <Glyph tone="text-muted-foreground">{ring}</Glyph>
export const ProgressGlyph = () => <Glyph tone="text-foreground">{ring}<path d="M8 4.2a3.8 3.8 0 0 1 0 7.6z" fill="currentColor" /></Glyph>
export const ReviewGlyph = () => <Glyph tone="text-brand">{ring}<circle cx="8" cy="8" r="2.6" fill="currentColor" /></Glyph>
export const DoneGlyph = () => <Glyph tone="text-status-done"><circle cx="8" cy="8" r="6.75" fill="currentColor" /><path d="M5 8.2l2.1 2.1L11 6" fill="none" stroke="var(--background)" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" /></Glyph>
export const FailGlyph = () => <Glyph tone="text-destructive">{ring}<path d="M5.8 5.8l4.4 4.4M10.2 5.8l-4.4 4.4" fill="none" {...mark} /></Glyph>
export const AskGlyph = () => <Glyph tone="text-status-ask">{ring}<path d="M6.4 5.6v4.8M9.6 5.6v4.8" fill="none" {...mark} /></Glyph>
export const CanceledGlyph = () => <Glyph tone="text-muted-foreground">{ring}<path d="M5.8 5.8l4.4 4.4M10.2 5.8l-4.4 4.4" fill="none" {...mark} /></Glyph>

export function StatusGlyph({ status }: { status: Status }) {
  switch (status) {
    case 'in_progress': return <ProgressGlyph />
    case 'in_review': return <ReviewGlyph />
    case 'done': return <DoneGlyph />
    case 'canceled': return <CanceledGlyph />
    case 'backlog': return <BacklogGlyph />
    default: return <TodoGlyph />
  }
}

// The wordmark's square with a dot, as drawn in the mockup.
export const Mark = () => <svg viewBox="0 0 18 18" aria-hidden="true"><rect x="2.25" y="2.25" width="13.5" height="13.5" rx="4" fill="none" stroke="currentColor" strokeWidth="1.5" /><circle cx="9" cy="9" r="2" fill="currentColor" /></svg>
