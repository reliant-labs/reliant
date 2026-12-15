/**
 * Measurement, not a gate: how much the chat transcript jags while the reader
 * scrolls through a chat whose rows carry images.
 *
 * Run it with `e2e/visual/run-measure.sh` (the pinned Playwright image, against
 * the build in dist/; see the header of that script). Its name is `*.measure.ts`
 * so neither playwright.config.ts nor playwright.visual.config.ts collect it;
 * only playwright.measure.config.ts does.
 *
 * Data: the `chat-image-scroll` overlay (src/fixtures/shop/overlays/imageScroll.ts):
 * 60 user/assistant pairs, three quarters of them with an image (a generate_image
 * result, a present_image result, a markdown image), GetAttachment answering real
 * 800x1000 / 1000x400 PNG bytes after 80ms. The CONTROL chat is the same shape
 * with prose instead of images: whatever it measures is the virtualizer's own
 * noise, and the difference between the two is the images'.
 *
 * Both chats are scrolled the same way: wheel from the end up to the first row,
 * then back down to the end, STEP px every FRAMES animation frames.
 *
 * What is counted (all per run, in the page, from a requestAnimationFrame sampler):
 *
 *   mediaRowHeightChanges   a row holding an image changed height between two
 *                           frames while mounted (placeholder -> img -> decoded)
 *   mediaRemounts           times such a row came back after unmounting
 *   remountsAtWrongHeight   remounts whose FIRST painted height differs (> 1px)
 *                           from the height the same row last settled at
 *   getAttachmentRequests   GetAttachment calls made, and per attachment id
 *   scriptScrollWrites      programmatic scrollTop/scrollTo/scrollBy writes on the
 *                           scroller (the virtualizer's corrections: a wheel scroll
 *                           makes none) and the px they moved
 *   jumpFrames, jumpPx      frames in which a VISIBLE row moved on screen by
 *                           something other than the wheel and the compensating
 *                           write (residual = row's top change + wheel delta,
 *                           where wheel delta = scrollTop change - script writes);
 *                           0 means every visible row moved exactly with the wheel
 *   visibleHeightChanges    height changes of rows that are in the viewport
 *   layoutShift             Chrome's layout-shift entries during the scroll
 */
import { readFileSync } from 'node:fs'
import path from 'node:path'

import { expect, test, type Page } from '@playwright/test'

import { installHarness, readProbe, settle } from './harness'

const IMAGE_CHAT = 'shop-chat-image-scroll'
const CONTROL_CHAT = 'shop-chat-image-scroll-text'
const STEP = Number(process.env.MEASURE_STEP || 240)
const FRAMES = Number(process.env.MEASURE_FRAMES || 3)
const MD_IMAGE_DELAY_MS = 80

/** The sampler's raw output, reduced to the numbers in the report. */
interface Raw {
  frames: number
  frameMs: number[]
  scrollMax: number
  rowsSeen: number
  mediaRows: number[]
  mediaRowHeightChanges: number
  mediaRemounts: number
  remountsAtWrongHeight: number
  remountSamples: { row: number; mountHeights: number[]; settled: number[] }[]
  lifecycles: { kind: string; heights: number[] }[]
  mountDom: string[]
  jumps: JumpFrame[]
  scriptScrollWrites: number
  scriptScrollWritePx: number
  jumpFrames: number
  jumpPx: number
  jumpMaxPx: number
  visibleHeightChanges: number
  visibleHeightChangePx: number
  layoutShiftCount: number
  layoutShiftScore: number
  fetches: { id: string; t: number }[]
}

/** One frame in which a visible row moved off the wheel path, and the rows that changed height or mounted in it. */
interface JumpFrame {
  residual: number
  writes: number
  wheel: number
  changes: { i: number; kind: string; mount: 'first' | 'remount' | 'mounted'; pos: string; dh: number }[]
}

/** Installed before the app: the GetAttachment log the overlay appends to. */
function fetchLog() {
  ;(globalThis as unknown as { __imageScrollFetches: unknown[] }).__imageScrollFetches = []
}

/** Installs the sampler in the page. Serialized into the page: it may not close over anything. */
function installSampler(): void {
  const sc = document.querySelector<HTMLElement>('[data-context="transcript"]')!
  const w = window as unknown as { __measure?: unknown }

  // Programmatic scroll writes: the virtualizer's corrections. A wheel scroll is none.
  let writes = 0
  let writePx = 0
  let frameWrites = 0
  const proto = Object.getOwnPropertyDescriptor(Element.prototype, 'scrollTop')!
  const record = (before: number) => {
    const delta = proto.get!.call(sc) - before
    if (delta !== 0) {
      writes += 1
      writePx += Math.abs(delta)
      frameWrites += delta
    }
  }
  Object.defineProperty(sc, 'scrollTop', {
    configurable: true,
    get() {
      return proto.get!.call(this)
    },
    set(value: number) {
      const before = proto.get!.call(this)
      proto.set!.call(this, value)
      record(before)
    },
  })
  for (const name of ['scrollTo', 'scrollBy'] as const) {
    const original = sc[name].bind(sc) as (...args: unknown[]) => void
    ;(sc as unknown as Record<string, unknown>)[name] = (...args: unknown[]) => {
      const before = proto.get!.call(sc)
      original(...args)
      record(before)
    }
  }

  let layoutShiftCount = 0
  let layoutShiftScore = 0
  new PerformanceObserver((list) => {
    for (const entry of list.getEntries() as unknown as { value: number }[]) {
      layoutShiftCount += 1
      layoutShiftScore += entry.value
    }
  }).observe({ type: 'layout-shift', buffered: false })

  interface Row { i: number; top: number; h: number }
  const isMedia = (el: Element) =>
    !!el.querySelector('[data-testid="message-generated-images"], img[src^="blob:"], img[src*="img.visual.invalid"]') ||
    (el.textContent ?? '').includes('Loading image...')

  const mediaRows = new Set<number>()
  const everSeen = new Set<number>()
  const mountedPrev = new Map<number, Row>()
  const life = new Map<number, number[]>()
  const mountDom: string[] = []
  const describe = (el: HTMLElement, h: number) => {
    const q = (sel: string) => el.querySelectorAll(sel).length
    return `h=${Math.round(h)} placeholders=${q('[aria-busy="true"]')} genImgs=${q('[data-testid="message-generated-images"] img')} mdLoading=${(el.textContent ?? '').includes('Loading image...') ? 1 : 0} mdImgs=${q('img[src*="img.visual.invalid"]')} imgs=${q('img')}`
  }
  const lifecycles: { kind: string; heights: number[] }[] = []
  const kindOf = (i: number) => (genRows.has(i) ? 'generated' : mediaRows.has(i) ? 'markdown' : 'text')
  const jumps: JumpFrame[] = []
  const genRows = new Set<number>()
  const settled = new Map<number, number[]>()
  const mountHeights = new Map<number, number[]>()
  let mediaRowHeightChanges = 0
  let mediaRemounts = 0
  let remountsAtWrongHeight = 0
  let jumpFrames = 0
  let jumpPx = 0
  let jumpMaxPx = 0
  let visibleHeightChanges = 0
  let visibleHeightChangePx = 0
  let prevScroll = proto.get!.call(sc) as number
  let prevTime = performance.now()
  let frames = 0
  const frameMs: number[] = []
  let running = true

  const tick = (now: number) => {
    if (!running) return
    frames += 1
    frameMs.push(now - prevTime)
    prevTime = now
    const scRect = sc.getBoundingClientRect()
    const vh = sc.clientHeight
    const scroll = proto.get!.call(sc) as number
    const wheel = scroll - prevScroll - frameWrites
    const current = new Map<number, Row>()
    for (const el of sc.querySelectorAll<HTMLElement>('[data-timeline-index][data-index]')) {
      const r = el.getBoundingClientRect()
      const row = { i: Number(el.dataset.index), top: r.top - scRect.top, h: r.height }
      current.set(row.i, row)
      if (isMedia(el)) mediaRows.add(row.i)
      if (!mountedPrev.has(row.i) && mediaRows.has(row.i) && mountDom.length < 40) mountDom.push(`row ${row.i} mount: ${describe(el, row.h)}`)
      else if (mountedPrev.has(row.i) && mediaRows.has(row.i) && Math.abs(row.h - mountedPrev.get(row.i)!.h) > 0.5 && mountDom.length < 40) mountDom.push(`row ${row.i} resize ${Math.round(mountedPrev.get(row.i)!.h)}->${describe(el, row.h)}`)
      if (el.querySelector('[data-testid="message-generated-images"]')) genRows.add(row.i)
    }

    let worst = 0
    const changes: JumpFrame['changes'] = []
    const posOf = (row: Row) => (row.top + row.h <= 0 ? 'above' : row.top >= vh ? 'below' : row.top < 0 ? 'spans-top' : row.top + row.h > vh ? 'spans-bottom' : 'inside')
    for (const [i, row] of current) {
      const before = mountedPrev.get(i)
      const media = mediaRows.has(i)
      if (!before) {
        changes.push({ i, kind: kindOf(i), mount: everSeen.has(i) ? 'remount' : 'first', pos: posOf(row), dh: 0 })
      }
      if (!before) {
        // A mount: its first painted height against where it last settled.
        if (media) {
          const heights = mountHeights.get(i) ?? []
          heights.push(row.h)
          mountHeights.set(i, heights)
          if (everSeen.has(i)) {
            mediaRemounts += 1
            const s = settled.get(i)
            if (s && Math.abs(s[s.length - 1] - row.h) > 1) remountsAtWrongHeight += 1
          }
        }
        everSeen.add(i)
        if (media) life.set(i, [Math.round(row.h)])
        continue
      }
      const visible = row.top + row.h > 0 && row.top < vh
      if (Math.abs(row.h - before.h) > 0.5) {
        changes.push({ i, kind: kindOf(i), mount: 'mounted', pos: posOf(row), dh: Math.round(row.h - before.h) })
        if (media) {
          mediaRowHeightChanges += 1
          life.get(i)?.push(Math.round(row.h))
        }
        if (visible) {
          visibleHeightChanges += 1
          visibleHeightChangePx += Math.abs(row.h - before.h)
        }
      }
      if (visible) {
        const residual = row.top - before.top + wheel
        if (Math.abs(residual) > Math.abs(worst)) worst = residual
      }
    }
    // A row that unmounted settled at the height it last had.
    for (const [i, row] of mountedPrev) {
      if (!current.has(i) && mediaRows.has(i)) {
        const s = settled.get(i) ?? []
        s.push(row.h)
        settled.set(i, s)
        const l = life.get(i)
        if (l) lifecycles.push({ kind: kindOf(i), heights: l })
        life.delete(i)
      }
    }
    if (Math.abs(worst) > 1) {
      jumpFrames += 1
      jumpPx += Math.abs(worst)
      jumpMaxPx = Math.max(jumpMaxPx, Math.abs(worst))
      jumps.push({ residual: Math.round(worst), writes: Math.round(frameWrites), wheel: Math.round(wheel), changes })
    }

    mountedPrev.clear()
    for (const [i, row] of current) mountedPrev.set(i, row)
    prevScroll = scroll
    frameWrites = 0
    requestAnimationFrame(tick)
  }
  requestAnimationFrame(tick)

  w.__measure = {
    stop(): Raw {
      running = false
      const mediaList = [...mediaRows].sort((a, b) => a - b)
      const samples = mediaList
        .filter((i) => (mountHeights.get(i)?.length ?? 0) > 1)
        .slice(0, 4)
        .map((i) => ({ row: i, mountHeights: mountHeights.get(i)!, settled: settled.get(i) ?? [] }))
      return {
        frames,
        frameMs,
        scrollMax: sc.scrollHeight - sc.clientHeight,
        rowsSeen: everSeen.size,
        mediaRows: mediaList,
        mediaRowHeightChanges,
        mediaRemounts,
        remountsAtWrongHeight,
        remountSamples: samples,
        lifecycles,
        mountDom,
        jumps,
        scriptScrollWrites: writes,
        scriptScrollWritePx: writePx,
        jumpFrames,
        jumpPx,
        jumpMaxPx,
        visibleHeightChanges,
        visibleHeightChangePx,
        layoutShiftCount,
        layoutShiftScore,
        fetches: (globalThis as unknown as { __imageScrollFetches: { id: string; t: number }[] }).__imageScrollFetches,
      }
    },
  }
}

const transcript = (page: Page) => page.locator('[data-context="transcript"]')
const frames = (page: Page, n: number) =>
  page.evaluate(
    (count) =>
      new Promise<void>((resolve) => {
        let left = count
        const next = () => (--left <= 0 ? resolve() : requestAnimationFrame(next))
        requestAnimationFrame(next)
      }),
    n,
  )

/** Wheel until the scroller reports it has stopped moving at the wanted end. */
async function wheelTo(page: Page, direction: 'up' | 'down') {
  const sign = direction === 'up' ? -1 : 1
  let still = 0
  for (let steps = 0; steps < 600 && still < 4; steps++) {
    const before = await transcript(page).evaluate((el) => el.scrollTop)
    await page.mouse.wheel(0, sign * STEP)
    await frames(page, FRAMES)
    const after = await transcript(page).evaluate((el) => el.scrollTop)
    still = Math.abs(after - before) < 1 ? still + 1 : 0
  }
}

const percentile = (values: number[], p: number) => {
  const sorted = [...values].sort((a, b) => a - b)
  return sorted.length ? sorted[Math.min(sorted.length - 1, Math.floor(sorted.length * p))] : 0
}

/** Per kind of image row: how many mounts, and the commonest height sequences a mount went through (px). */
function lifecycleSummary(lifecycles: Raw['lifecycles']) {
  const out: Record<string, { mounts: number; withHeightChange: number; commonSequences: { heights: number[]; count: number }[] }> = {}
  for (const kind of ['generated', 'markdown']) {
    const own = lifecycles.filter((l) => l.kind === kind)
    const counts = new Map<string, number>()
    for (const l of own) counts.set(l.heights.join('>'), (counts.get(l.heights.join('>')) ?? 0) + 1)
    out[kind] = {
      mounts: own.length,
      withHeightChange: own.filter((l) => l.heights.length > 1).length,
      commonSequences: [...counts.entries()]
        .sort((a, b) => b[1] - a[1])
        .slice(0, 4)
        .map(([k, count]) => ({ heights: k.split('>').map(Number), count })),
    }
  }
  return out
}

/**
 * What each jump frame had going on: the rows that changed height or mounted in
 * it, by kind, whether it was the row's first mount ever, and where it sat
 * against the viewport. A frame with several changes counts under each.
 */
function classifyJumps(jumps: JumpFrame[]) {
  const tally = new Map<string, { frames: number; px: number }>()
  const quiet: number[] = []
  for (const j of jumps) {
    const keys = new Set(j.changes.map((c) => `${c.kind} ${c.mount === 'mounted' ? (c.dh > 0 ? 'grew' : 'shrank') : c.mount + '-mount'} @${c.pos}`))
    if (keys.size === 0) quiet.push(j.residual)
    for (const k of keys) {
      const t = tally.get(k) ?? { frames: 0, px: 0 }
      t.frames += 1
      t.px += Math.abs(j.residual)
      tally.set(k, t)
    }
  }
  return {
    total: jumps.length,
    noRowChange: { frames: quiet.length, residuals: quiet.slice(0, 12) },
    byCause: [...tally.entries()].sort((a, b) => b[1].frames - a[1].frames).map(([cause, t]) => ({ cause, frames: t.frames, px: Math.round(t.px) })),
    sample: jumps.slice(0, 6),
  }
}

async function measure(page: Page, chatId: string) {
  let markdownRequests = 0
  await page.route('https://img.visual.invalid/**', async (route) => {
    markdownRequests += 1
    await new Promise((resolve) => setTimeout(resolve, MD_IMAGE_DELAY_MS))
    // The 800x1000 PNG the overlay serves for attachments, as a real network image.
    const png = Buffer.from(PORTRAIT_PNG_B64, 'base64')
    await route.fulfill({ status: 200, contentType: 'image/png', body: png })
  })
  await page.addInitScript(fetchLog)
  await installHarness(page, { overlays: ['chat-image-scroll'] })
  await page.goto(`/c/${chatId}`)
  await expect(page.getByText('Scenario 60:').first()).toBeVisible({ timeout: 20_000 })
  await settle(page)
  // The chat opens at its end; give late measurements a moment to land.
  await frames(page, 10)
  await page.mouse.move(720, 450)

  await page.evaluate(installSampler)
  await wheelTo(page, 'up')
  const top = await transcript(page).evaluate((el) => el.scrollTop)
  await wheelTo(page, 'down')
  await frames(page, 10)
  const raw = (await page.evaluate(() => (window as unknown as { __measure: { stop(): unknown } }).__measure.stop())) as Raw
  const probe = (await readProbe(page))!

  const perId = new Map<string, number>()
  for (const f of raw.fetches) perId.set(f.id, (perId.get(f.id) ?? 0) + 1)
  const summary = {
    chat: chatId,
    scroll: { stepPx: STEP, framesPerStep: FRAMES, scrollMax: Math.round(raw.scrollMax), reachedTop: top <= 1 },
    rows: { seen: raw.rowsSeen, media: raw.mediaRows.length },
    frames: { count: raw.frames, p95Ms: Math.round(percentile(raw.frameMs, 0.95)), maxMs: Math.round(Math.max(...raw.frameMs)) },
    mediaRowHeightChanges: raw.mediaRowHeightChanges,
    mediaRemounts: raw.mediaRemounts,
    remountsAtWrongHeight: raw.remountsAtWrongHeight,
    getAttachmentRequests: {
      total: raw.fetches.length,
      probeRpcCount: probe.rpcs['reliant.v1.AttachmentService/GetAttachment'] ?? 0,
      uniqueIds: perId.size,
      maxPerId: Math.max(0, ...perId.values()),
      markdownImageRequests: markdownRequests,
    },
    scriptScrollWrites: { count: raw.scriptScrollWrites, px: Math.round(raw.scriptScrollWritePx) },
    jump: { frames: raw.jumpFrames, totalPx: Math.round(raw.jumpPx), maxPx: Math.round(raw.jumpMaxPx) },
    visibleHeightChanges: { count: raw.visibleHeightChanges, px: Math.round(raw.visibleHeightChangePx) },
    layoutShift: { count: raw.layoutShiftCount, score: Number(raw.layoutShiftScore.toFixed(4)) },
    jumpClasses: classifyJumps(raw.jumps),
    mountDomSample: raw.mountDom.slice(0, 16),
    lifecycleKinds: lifecycleSummary(raw.lifecycles),
    remountSamples: raw.remountSamples.map((s) => ({ row: s.row, mountHeights: s.mountHeights.map(Math.round), settled: s.settled.map(Math.round) })),
  }
  return { summary, raw }
}

test.describe.configure({ mode: 'serial' })

for (const [label, chatId] of [['images', IMAGE_CHAT], ['control (no images)', CONTROL_CHAT]] as const) {
  test(`transcript scroll: ${label}`, async ({ page }, testInfo) => {
    const { summary, raw } = await measure(page, chatId)
    console.log(`MEASURE_JSON ${JSON.stringify(summary)}`)
    await testInfo.attach('summary.json', { body: JSON.stringify(summary, null, 2), contentType: 'application/json' })
    // The numbers mean nothing if the scroll never covered the chat.
    expect(summary.scroll.reachedTop, 'the wheel reached the first row').toBe(true)
    expect(raw.rowsSeen, 'rows the virtualizer mounted over the scroll').toBeGreaterThan(40)
    if (chatId === IMAGE_CHAT) {
      expect(raw.mediaRows.length, 'rows holding an image').toBeGreaterThan(20)
      expect(summary.getAttachmentRequests.total, 'GetAttachment calls').toBeGreaterThan(0)
    }
  })
}

// The overlay's 800x1000 PNG, for the markdown images' network route.
const PORTRAIT_PNG_B64 = /PORTRAIT_B64 = "([^"]+)"/.exec(
  readFileSync(path.join(process.cwd(), 'src/fixtures/shop/overlays/imageScroll.ts'), 'utf8'),
)![1]
