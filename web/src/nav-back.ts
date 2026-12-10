import type { AnyRouter } from '@tanstack/react-router'
import { markAppBack } from './transitions'

export function goBack(router: AnyRouter, fallbackTo: string, fallbackParams?: Record<string, string>) {
  markAppBack()
  if (router.history.canGoBack()) {
    router.history.back()
    return
  }
  void router.navigate({ to: fallbackTo, ...(fallbackParams && { params: fallbackParams }), replace: true })
}
