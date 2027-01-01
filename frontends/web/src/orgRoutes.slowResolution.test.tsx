/**
 * An org page whose org takes longer to resolve than the router's pending
 * time: the router shows its spinner first, with no commit hook
 * (lib/routeOrg.ts). Real router, real layout, real
 * interceptor; `defaultPendingMs` is short so that nothing here waits a second.
 */
import { create } from '@bufbuild/protobuf'
import { createClient, createRouterTransport } from '@connectrpc/connect'
import { act, render, screen, waitFor } from '@testing-library/react'
import { createMemoryHistory, createRootRoute, createRoute, createRouter, Outlet, RouterProvider } from '@tanstack/react-router'
import { useEffect, type ReactNode } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { orgInterceptor, PENDING_ORG_WAIT_MS } from './api/orgInterceptor'
import { ChatService, StartChatResponseSchema } from './gen/reliant/v1/chat_pb'
import { beginSessionTransition, resetSessionOwnerForTests, setSessionOwner } from './lib/auth/sessionOwner'
import { resetOrgArrivalNoticeForTests, useOrgArrivalNotice } from './lib/orgArrivalNotice'
import type { OrgRoutingDeps } from './lib/orgRouting'
import { clearRouteOrgForAccountTransition, getRouteOrgScope, resolveRouteOrgAfterAccountTransition, routeOrgScopeHooks, useRouteOrgScope } from './lib/routeOrg'
import { createOrgLayoutRoute } from './orgRoutes'
import type { MyOrgs } from './services/controlPlane/orgs'
import { bindActiveOrgUser, useActiveOrgStore } from './store/activeOrgStore'

const reportTypedFailure = vi.hoisted(() => vi.fn())
vi.mock('./lib/errorReporting', async (original) => ({ ...(await original<typeof import('./lib/errorReporting')>()), reportTypedFailure }))
vi.mock('./services/controlPlane/config', () => ({ CONTROL_PLANE_API_URL: 'https://cp.test', hasControlPlane: true }))

const org = (id: string, slug: string, name: string) => ({ id, slug, name, role: 'owner', isOwner: true, isDefault: false })
const MINE: MyOrgs = { orgs: [org('org-a', 'acme', 'Acme'), org('org-b', 'side', 'Side')], defaultOrgId: 'org-a' }

/**
 * Every membership read, answered by the test. Not inside act(): between two
 * overlapping loads the router re-renders its pending page until the later
 * one is answered, and act() would wait for that to stop.
 */
interface Read {
  answer: (orgs?: MyOrgs) => void
  fail: () => void
}
let reads: Read[]
/** Every StartChat that reached the wire, by the org it named. */
let sent: Array<string | undefined>
let user: string

const deps: OrgRoutingDeps = {
  signedInUser: async () => user,
  hasOrgs: () => true,
  listOrgs: () =>
    new Promise<MyOrgs>((resolve, reject) => {
      reads.push({
        answer: (orgs = MINE) => resolve(orgs),
        fail: () => reject(new Error('offline')),
      })
    }),
}

const chat = createClient(
  ChatService,
  createRouterTransport(
    ({ service }) => {
      service(ChatService, {
        startChat: (req) => {
          sent.push(req.orgId)
          return create(StartChatResponseSchema, {})
        },
      })
    },
    { transport: { interceptors: [orgInterceptor] } },
  ),
)
/** A StartChat that names no org, as the voice call's: its outcome, "sent" or the refusal. */
const startChat = () =>
  chat.startChat({ projectId: 'p-1' }).then(
    () => 'sent',
    (error: Error) => error.message,
  )

const PassThrough = ({ children }: { children: ReactNode }) => <>{children}</>
let onMount: (() => void) | null

function Page() {
  useEffect(() => void onMount?.(), [])
  return <div data-testid="page">{JSON.stringify(getRouteOrgScope())}</div>
}

function open(url: string, pendingMs = 5) {
  const root = createRootRoute({ component: () => <Outlet />, ...routeOrgScopeHooks })
  const layout = createOrgLayoutRoute(() => root, { Guard: PassThrough, deps })
  const inbox = createRoute({ getParentRoute: () => layout, path: '/inbox', component: Page })
  const other = createRoute({ getParentRoute: () => layout, path: '/other', component: () => <div data-testid="other" /> })
  const settings = createRoute({ getParentRoute: () => root, path: '/settings', component: () => <div data-testid="settings" /> })
  const router = createRouter({
    routeTree: root.addChildren([settings, layout.addChildren([inbox, other])]),
    history: createMemoryHistory({ initialEntries: [url] }),
    defaultPendingMs: pendingMs,
    defaultPendingMinMs: 0,
  })
  ;(globalThis as { __RELIANT_ROUTER?: unknown }).__RELIANT_ROUTER = router
  useRouteOrgScope.setState({ scope: url.startsWith('/o/') ? { kind: 'pending' } : { kind: 'legacy' } })
  render(<RouterProvider router={router} />)
  return router
}

type TestRouter = ReturnType<typeof open>
const committed = (router: TestRouter) => router.state.matches.at(-1)?.pathname
/** The router shows the spinner of `path`, with its org still unknown. */
async function committedEarly(router: TestRouter, path: string) {
  await waitFor(() => expect(committed(router)).toBe(path))
  expect(screen.queryByTestId('page')).toBeNull()
  expect(getRouteOrgScope().kind).toBe('pending')
}
const go = (router: TestRouter, href: string) => act(async () => void router.navigate({ href }))
const read = async (n: number) => {
  await waitFor(() => expect(reads.length).toBeGreaterThan(n))
  return reads[n]!
}

beforeEach(() => {
  sessionStorage.clear()
  localStorage.clear()
  reads = []
  sent = []
  user = 'alice'
  onMount = null
  reportTypedFailure.mockClear()
  resetSessionOwnerForTests()
  setSessionOwner(user)
  resetOrgArrivalNoticeForTests()
  useActiveOrgStore.setState({ userId: null, chosenId: null, effectiveId: null, resolved: false, failure: null, segments: {} })
  bindActiveOrgUser(user)
})

afterEach(() => {
  vi.useRealTimers()
  delete (globalThis as { __RELIANT_ROUTER?: unknown }).__RELIANT_ROUTER
})

describe('an org page whose org resolves slowly', () => {
  it("holds a StartChat made meanwhile, and sends it once in the person's own org", async () => {
    const router = open('/o/acme/inbox')
    await committedEarly(router, '/o/acme/inbox')
    const request = startChat()
    ;(await read(0)).answer()
    expect(await request).toBe('sent')
    expect(sent).toEqual(['org-a'])
    expect(await screen.findByTestId('page')).toBeInTheDocument()
    expect(getRouteOrgScope()).toEqual({ kind: 'member', org: { id: 'org-a', slug: 'acme' } })
    expect(await startChat()).toBe('sent')
    expect(sent).toEqual(['org-a', 'org-a'])
  })

  it('renders the page only once the scope has settled, so its first request goes out', async () => {
    let first: Promise<string> | undefined
    onMount = () => (first = startChat())
    open('/o/side/inbox')
    ;(await read(0)).answer()
    expect(await screen.findByTestId('page')).toHaveTextContent('"kind":"member"')
    expect(await first).toBe('sent')
    expect(sent).toEqual(['org-b'])
  })

  it('settles when entered from a page outside the org tree, and says once that the org changed', async () => {
    const notices: string[] = []
    const stop = useOrgArrivalNotice.subscribe(({ notice }) => notice && notices.push(notice.message))
    const router = open('/settings')
    await screen.findByTestId('settings')
    await go(router, '/o/side/inbox')
    await committedEarly(router, '/o/side/inbox')
    ;(await read(0)).answer()
    await screen.findByTestId('page')
    expect(await startChat()).toBe('sent')
    expect(sent).toEqual(['org-b'])
    expect(useActiveOrgStore.getState().chosenId).toBe('org-b')
    expect(notices).toEqual(['Switched to Side to open this link.'])
    stop()
  })

  it("ends as denied for someone else's org, and sends nothing", async () => {
    const router = open('/o/not-mine/inbox')
    await committedEarly(router, '/o/not-mine/inbox')
    const request = startChat()
    ;(await read(0)).answer()
    expect(await request).toContain('not one of yours')
    expect(await screen.findByTestId('org-access-denied')).toBeInTheDocument()
    expect(getRouteOrgScope()).toEqual({ kind: 'denied', reason: 'not-member' })
    expect(await startChat()).toContain('not one of yours')
    expect(sent).toEqual([])
  })

  it('says the organizations could not be loaded when the check fails, and recovers on a slow Try again', async () => {
    const router = open('/o/acme/inbox')
    await committedEarly(router, '/o/acme/inbox')
    const request = startChat()
    ;(await read(0)).fail()
    expect(await request).toContain('Your organizations could not be loaded')
    expect(sent).toEqual([])

    const retry = await screen.findByTestId('org-load-retry')
    await act(async () => retry.click())
    const second = await read(1)
    await new Promise((resolve) => setTimeout(resolve, 50)) // past the pending time again
    expect(await startChat()).toContain('Your organizations could not be loaded')
    expect(sent).toEqual([])
    second.answer()
    await screen.findByTestId('page')
    expect(await startChat()).toBe('sent')
    expect(sent).toEqual(['org-a'])
  })

  it.each([
    ['another org', '/o/acme/inbox', 'page'],
    ['a page outside the org tree', '/settings', 'settings'],
  ])('sends nothing while the spinner stands for an org not yet known, coming from %s', async (_, from, testid) => {
    useActiveOrgStore.setState({ chosenId: 'org-a', effectiveId: 'org-a', segments: { 'org-a': 'acme' } })
    const router = open(from)
    if (testid === 'page') (await read(0)).answer()
    await screen.findByTestId(testid)
    const asked = reads.length
    await go(router, '/o/side/inbox')
    // The page left behind is gone or hidden: the spinner is what is on screen.
    await waitFor(() => {
      const left = screen.queryByTestId(testid)
      if (left) expect(left).not.toBeVisible()
    })
    const request = startChat()
    await new Promise((resolve) => setTimeout(resolve, 20))
    expect(sent).toEqual([])
    ;(await read(asked)).answer()
    expect(await request).toBe('sent')
    expect(sent).toEqual(['org-b'])
  })

  it('asks again for the next account when it changes while an org page is on its way, its spinner not yet up', async () => {
    const router = open('/settings', 60_000)
    await screen.findByTestId('settings')
    await go(router, '/o/acme/inbox')
    await read(0)
    user = 'bob'
    await act(async () => {
      beginSessionTransition()
      clearRouteOrgForAccountTransition()
      setSessionOwner(user)
      resolveRouteOrgAfterAccountTransition()
    })
    ;(await read(1)).answer()
    ;(await read(0)).answer()
    await screen.findByTestId('page')
    expect(await startChat()).toBe('sent')
    expect(sent).toEqual(['org-a'])
  })

  it('does not send a held request in the org of a second navigation', async () => {
    const router = open('/settings')
    await screen.findByTestId('settings')
    await go(router, '/o/acme/inbox')
    await committedEarly(router, '/o/acme/inbox')
    const request = startChat()
    await go(router, '/o/side/inbox')
    await committedEarly(router, '/o/side/inbox')
    ;(await read(1)).answer()
    ;(await read(0)).answer()
    expect(await request).toContain('You went to another page')
    expect(sent).toEqual([])
    await screen.findByTestId('page')
    expect(await startChat()).toBe('sent')
    expect(sent).toEqual(['org-b'])
  })

  it.each([
    ['another org', 'org-b', 'side'],
    ['the same org', 'org-a', 'acme'],
  ])('does not send a held request after leaving the org tree, with the tab in %s', async (_, id, slug) => {
    useActiveOrgStore.setState({ chosenId: id, effectiveId: id, segments: { [id]: slug } })
    const router = open('/o/acme/inbox')
    await committedEarly(router, '/o/acme/inbox')
    const request = startChat()
    await go(router, '/settings')
    await screen.findByTestId('settings')
    expect(await request).toContain('You went to another page')
    ;(await read(0)).answer()
    expect(getRouteOrgScope()).toEqual({ kind: 'legacy' })
    expect(sent).toEqual([])
  })

  it('sends a held request once, in its org, when the person goes to another page of the same org', async () => {
    const router = open('/o/acme/inbox')
    await committedEarly(router, '/o/acme/inbox')
    const request = startChat()
    await go(router, '/o/acme/other')
    ;(await read(0)).answer()
    ;(await read(1)).answer()
    await screen.findByTestId('other')
    expect(await request).toBe('sent')
    expect(sent).toEqual(['org-a'])
  })

  it('does not send a request held for one account as the next, and the page still settles', async () => {
    const router = open('/o/acme/inbox')
    await committedEarly(router, '/o/acme/inbox')
    const request = startChat()
    await act(async () => {
      beginSessionTransition()
      clearRouteOrgForAccountTransition()
    })
    const during = startChat()
    user = 'bob'
    await act(async () => {
      setSessionOwner(user)
      resolveRouteOrgAfterAccountTransition()
    })
    ;(await read(0)).answer()
    ;(await read(1)).answer()
    expect(await request).toContain('Your account changed')
    expect(await during).toContain('Your account changed')
    expect(sent).toEqual([])
    await screen.findByTestId('page')
    expect(await startChat()).toBe('sent')
    expect(sent).toEqual(['org-a'])
  })

  it('says the check is not done yet when the wait runs out, records it once, and still recovers', async () => {
    const router = open('/o/acme/inbox')
    await committedEarly(router, '/o/acme/inbox')
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    const requests = [startChat(), startChat()]
    await vi.advanceTimersByTimeAsync(PENDING_ORG_WAIT_MS)
    vi.useRealTimers()
    for (const message of await Promise.all(requests)) {
      expect(message).toContain('could not check yet')
      expect(message).not.toContain('not one of yours')
    }
    expect(sent).toEqual([])
    expect(reportTypedFailure.mock.calls).toEqual([['OrgScopeRefused', 'request not sent: page organization timeout', { rpc: 'StartChat' }]])
    ;(await read(0)).answer()
    await screen.findByTestId('page')
    expect(await startChat()).toBe('sent')
    expect(sent).toEqual(['org-a'])
  })
})
