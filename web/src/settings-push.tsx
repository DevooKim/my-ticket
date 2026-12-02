import { Switch } from '@base-ui/react/switch'
import { type ReactNode } from 'react'
import { pushKindOn, pushKinds, usePush } from './push'
import { store, useRows } from './store/hooks'

function SwitchRow({ label, checked, disabled, onChange }: { label: string; checked: boolean; disabled?: boolean; onChange: (checked: boolean) => void }) {
  return <label className="switch-row">
    <span>{label}</span>
    <Switch.Root className="switch" checked={checked} disabled={disabled} onCheckedChange={onChange}><Switch.Thumb className="switch-thumb" /></Switch.Root>
  </label>
}

const notes: Record<'unsupported' | 'server-off' | 'denied', string> = {
  unsupported: '이 기기에서는 알림을 쓸 수 없습니다. iPhone은 홈 화면에 추가한 앱에서 켤 수 있습니다.',
  'server-off': '서버에 알림이 설정되어 있지 않습니다.',
  denied: '알림이 차단되어 있습니다. 브라우저 설정에서 허용해 주세요.',
}

export function NotificationSettings() {
  const settings = useRows('settings')
  const { state, enable, disable } = usePush()
  let note: ReactNode = null
  if (state.kind === 'unsupported' || state.kind === 'server-off' || state.kind === 'denied') note = <p className="text-muted-foreground" role="status">{notes[state.kind]}</p>
  return <section id="notifications" className="glass-panel settings-section">
    <h2>알림</h2>
    {state.kind !== 'loading' && <SwitchRow
      label="이 기기에서 알림 받기"
      checked={state.kind === 'ready' && state.on}
      disabled={state.kind !== 'ready' || state.busy}
      onChange={async on => {
        if (!(await (on ? enable() : disable()))) store.notify('알림 바꾸기')
      }}
    />}
    {note}
    {state.kind === 'ready' && <div className="grid border-t border-hair pt-2">
      {pushKinds.map(({ kind, label }) => <SwitchRow key={kind} label={label} checked={pushKindOn(settings, kind)}
        onChange={on => { void store.request('setting.set', { key: `push_${kind}`, value: on }) }} />)}
    </div>}
  </section>
}
