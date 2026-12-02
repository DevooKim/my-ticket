import { useState, type ReactElement, type ReactNode } from 'react'
import { Button } from './components/ui/button'
import { Sheet } from './issue-ui'

// A sheet that asks before a destructive action; the trigger is the button that opens it.
export function Confirm({ title, trigger, confirmLabel, onConfirm, children }: {
  title: string; trigger: ReactElement; confirmLabel: string; onConfirm: () => void; children?: ReactNode
}) {
  const [open, setOpen] = useState(false)
  return <Sheet title={title} open={open} onOpenChange={setOpen} trigger={trigger}>
    {children}
    <div className="flex justify-end gap-2 pt-2">
      <Button variant="outline" className="mobile-control" onClick={() => setOpen(false)}>취소</Button>
      <Button variant="destructive" className="mobile-control" onClick={() => {
        setOpen(false)
        onConfirm()
      }}>{confirmLabel}</Button>
    </div>
  </Sheet>
}
