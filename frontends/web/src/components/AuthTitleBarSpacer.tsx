import { useTitleBarChrome } from '@/hooks/useTitleBarChrome'

/** Preserve the auth screens' spacing while only making custom chrome draggable. */
export function AuthTitleBarSpacer() {
  const { hasCustomChrome, dragRegionStyle } = useTitleBarChrome()

  return <div className={`${hasCustomChrome ? 'drag-region ' : ''}h-12 flex-shrink-0`} style={dragRegionStyle} />
}
