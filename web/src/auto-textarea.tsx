import { useLayoutEffect, useRef, type ComponentProps, type KeyboardEvent } from 'react'

// A textarea that grows with its text. A max-height set in CSS turns the growth into a scroll.
export function AutoTextarea({ value, ref, ...props }: ComponentProps<'textarea'> & { value: string }) {
  const area = useRef<HTMLTextAreaElement | null>(null)
  useLayoutEffect(() => {
    const element = area.current
    if (!element) return
    element.style.height = 'auto'
    element.style.height = `${element.scrollHeight + element.offsetHeight - element.clientHeight}px`
  }, [value])
  return <textarea ref={node => {
    area.current = node
    if (typeof ref === 'function') ref(node)
    else if (ref) ref.current = node
  }} value={value} {...props} />
}

export const submitKey = (event: KeyboardEvent) => event.key === 'Enter' && (event.metaKey || event.ctrlKey)
