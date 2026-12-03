import { useState, type ReactElement, type ReactNode } from 'react'
import { Button } from './components/ui/button'
import { Sheet } from './issue-ui'

// A sheet that asks before a destructive action. It opens from `trigger`, or from `open` when a menu item asks.
export function Confirm({ title, trigger, open, onOpenChange, confirmLabel, confirmVariant = 'destructive', onConfirm, children }: {
  title: string; trigger?: ReactElement; open?: boolean; onOpenChange?: (open: boolean) => void
  confirmLabel: string; confirmVariant?: 'destructive' | 'default'; onConfirm: () => void; children?: ReactNode
}) {
  const [own, setOwn] = useState(false)
  const visible = open ?? own
  const change = (next: boolean) => {
    setOwn(next)
    onOpenChange?.(next)
  }
  return <Sheet title={title} open={visible} onOpenChange={change} trigger={trigger}>
    {children}
    <div className="flex justify-end gap-2 pt-2">
      <Button variant="outline" className="mobile-control" onClick={() => change(false)}>취소</Button>
      <Button variant={confirmVariant} className="mobile-control" onClick={() => {
        change(false)
        onConfirm()
      }}>{confirmLabel}</Button>
    </div>
  </Sheet>
}
