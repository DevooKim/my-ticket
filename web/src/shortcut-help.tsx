import { Dialog } from '@base-ui/react/dialog'
import { shortcutList } from './keys'

export function ShortcutHelp({ onClose }: { onClose: () => void }) {
  return <Dialog.Root open onOpenChange={open => { if (!open) onClose() }}>
    <Dialog.Portal>
      <Dialog.Backdrop className="sheet-scrim" />
      <Dialog.Viewport className="sheet-viewport">
        <Dialog.Popup className="sheet-popup solid-popup bg-popover">
          <Dialog.Title className="text-xl font-medium">단축키</Dialog.Title>
          <dl className="shortcut-list">
            {shortcutList.map(item => <div key={item.label}>
              <dt>{item.label}</dt>
              <dd>{item.keys.map(key => <kbd key={key} className="kbd">{key}</kbd>)}</dd>
            </div>)}
          </dl>
        </Dialog.Popup>
      </Dialog.Viewport>
    </Dialog.Portal>
  </Dialog.Root>
}
