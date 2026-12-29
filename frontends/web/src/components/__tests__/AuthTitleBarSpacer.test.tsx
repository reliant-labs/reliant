import { afterEach, describe, expect, it, vi } from 'vitest'
import { cleanup, render } from '@testing-library/react'
import { AuthTitleBarSpacer } from '../AuthTitleBarSpacer'
import { LoadingSpinner } from '../Layout/LoadingSpinner'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

describe('startup title bars', () => {
  it.each([
    ['browser', undefined, false],
    ['custom Electron chrome', { platform: 'darwin' }, true],
    ['native macOS title bar', { platform: 'darwin', nativeTitleBar: true }, false],
  ])('uses drag regions only for custom chrome: %s', (_name, electronAPI, draggable) => {
    vi.stubGlobal('electronAPI', electronAPI)
    const { container: auth } = render(<AuthTitleBarSpacer />)
    const { container: loading } = render(<LoadingSpinner escapable={false} />)
    const spacer = auth.firstElementChild as HTMLElement
    const header = loading.querySelector('.h-12') as HTMLElement

    expect(spacer.classList.contains('drag-region')).toBe(draggable)
    expect(spacer.classList.contains('h-12')).toBe(true)
    expect((spacer.style as CSSStyleDeclaration & { WebkitAppRegion?: string }).WebkitAppRegion || '').toBe(draggable ? 'drag' : '')
    expect((header.style as CSSStyleDeclaration & { WebkitAppRegion?: string }).WebkitAppRegion || '').toBe(draggable ? 'drag' : '')
    expect(header.style.paddingLeft).toBe(draggable ? '80px' : '12px')
  })
})
