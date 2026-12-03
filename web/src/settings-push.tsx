import { Switch } from '@base-ui/react/switch'
import { pushKindOn, pushKinds } from './push'
import { AreaHead, Group, useSettingsData } from './settings-ui'
import { store, useMySettings } from './store/hooks'

function SwitchRow({ label, note, checked, disabled, onChange }: { label: string; note?: string; checked: boolean; disabled?: boolean; onChange: (checked: boolean) => void }) {
  return <label className="set-row switch-row">
    <span className="set-grow"><span>{label}</span>{note && <span className="set-sub" role="status">{note}</span>}</span>
    <Switch.Root className="switch" checked={checked} disabled={disabled} onCheckedChange={onChange}><Switch.Thumb className="switch-thumb" /></Switch.Root>
  </label>
}

const notes: Record<'unsupported' | 'server-off' | 'denied', string> = {
  unsupported: '이 기기에서는 알림을 쓸 수 없습니다. iPhone은 홈 화면에 추가한 앱에서 켤 수 있습니다.',
  'server-off': '서버에 알림이 설정되어 있지 않습니다.',
  denied: '알림이 차단되어 있습니다. 브라우저 설정에서 허용해 주세요.',
}

// "This device" is a browser subscription; the kinds are server settings and reach every device (SPEC §11).
export function NotificationSettings() {
  const settings = useMySettings()
  const { push: { state, enable, disable } } = useSettingsData()
  const note = state.kind === 'unsupported' || state.kind === 'server-off' || state.kind === 'denied' ? notes[state.kind] : undefined
  return <div className="settings-stack">
    <AreaHead title="알림" />
    <Group title="이 기기">
      <SwitchRow label="이 기기에서 알림 받기" note={note} checked={state.kind === 'ready' && state.on} disabled={state.kind !== 'ready' || state.busy}
        onChange={async on => { if (!(await (on ? enable() : disable()))) store.notify('알림 바꾸기') }} />
    </Group>
    <Group title="받을 알림 · 모든 기기에 적용">
      {pushKinds.map(({ kind, label }) => <SwitchRow key={kind} label={label} checked={pushKindOn(settings, kind)}
        onChange={on => { void store.request('setting.set', { key: `push_${kind}`, value: on }) }} />)}
    </Group>
  </div>
}
