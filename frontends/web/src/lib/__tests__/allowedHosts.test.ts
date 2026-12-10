// Copyright (c) 2025 Reliant Labs

/**
 * The allowed-hosts entry check: every real host passes, however much it
 * looks like a key's prefix or token; every real key format is cleared, and
 * no refusal quotes what was entered.
 */

import { describe, expect, it } from 'vitest'

import { MAX_ALLOWED_HOSTS, normalizeHostEntry, splitHostEntries, UNPINNED_REFUSED_FROM, unpinnedDeadlineLabel, unpinnedNotice } from '../allowedHosts'

// Hosts whose names start like a key prefix, or carry a 40+ character label.
const REAL_HOSTS = [
  'pkg.go.dev',
  'sky.com',
  'Sky.com',
  'skyscanner.net',
  'sketchfab.com',
  'ghost.io',
  'rk.example.com',
  'sk-telecom.example.com',
  'pk-api.example.com',
  'rk-edge.example.com',
  'glpat-proxy.example.com',
  'xoxb-relay.example.com',
  'akia.example.com',
  'aiza.example.com',
  'xoxo.example.com',
  'glpat.example.com',
  'ya29.example.com',
  'api.attio.com',
  'api.github.com',
  'hooks.slack.com',
  'internal-my-load-balancer-1234567890abcdef1234.us-east-1.elb.amazonaws.com',
  'a1234567890b1234567890c1234567890d1234567890e1234567890f1234567.example.com', // a 63-character label
  'xn--bcher-kva.example',
  'bücher.example',
]

// Key formats: fake values in each real shape. Each is assembled at run time
// (prefix + body) so the source holds no token-shaped literal for a secret
// scanner to flag.
const key = (prefix: string, body: string) => prefix + body
const BODY = 'A1b2C3d4E5f6G7h8J9k0L1m2N3p4Q5r6S7t8'
const REAL_KEYS = [
  key('sk-', 'live-' + BODY),
  key('sk-', 'proj-abcDEF123456'),
  key('sk_', 'test_51Habc123'),
  key('pk_', 'live_51Habc123'),
  key('rk_', 'live_51Habc123'),
  key('ghp_', BODY),
  key('gho_', BODY),
  key('github_pat_', '11ABCDEFG0_' + BODY),
  key('glpat-', 'xxxxxxxxxxxxxxxxxxxx'),
  key('xoxb-', 'not-a-real-slack-token'),
  key('xoxp-', 'not-a-real-slack-token'),
  key('AKIA', 'IOSFODNN7EXAMPLE'),
  key('ASIA', 'IOSFODNN7EXAMPLE'),
  key('AIza', 'Sy' + BODY),
  key('ya29.', 'a0AfH6SMBx_' + BODY),
  key('eyJhbGciOiJIUzI1NiJ9.', 'eyJzdWIiOiIxMjM0In0.Sfl_' + BODY),
  'a3f9c2e17b4d48e6a0b1c2d3e4f5a6b7',
  'shortkey123',
  // Would also parse as a host (segments without - or _): a JWT is cleared
  // before the host rules run.
  key('eyJhbGciOiJIUzI1NiJ9.', 'eyJzdWIiOiIxMjM0In0.' + 'Sfl' + 'K'.repeat(40)),
]

describe('normalizeHostEntry', () => {
  it.each(REAL_HOSTS)('accepts the host %s', (host) => {
    const result = normalizeHostEntry(host)
    expect(result.ok).toBe(true)
  })

  it.each(REAL_KEYS)('clears the key-shaped entry %s without quoting it', (key) => {
    const result = normalizeHostEntry(key)
    expect(result.ok).toBe(false)
    if (result.ok) return
    expect(result.secret).toBe(true)
    expect(result.reason).not.toContain(key)
  })

  it('clears a valid-host-shaped value with a prefix no host can start with', () => {
    expect(normalizeHostEntry(key('sk_', 'live.example'))).toMatchObject({ ok: false, secret: true })
    expect(normalizeHostEntry(key('AKIA', 'EXAMPLE.example.com'))).toMatchObject({ ok: false, secret: true })
  })

  it('accepted gap: a dotted, key-looking value that is a valid host becomes a chip', () => {
    // Real sk-/pk-/rk- keys have no dot, so the host rules clear them; refusing
    // every host that starts sk- would leave no way to list it.
    expect(normalizeHostEntry(key('sk-', 'abc.def'))).toEqual({ ok: true, host: 'sk-abc.def' })
  })

  it('normalizes: trimmed, lower case, no trailing dot, Unicode as ASCII', () => {
    expect(normalizeHostEntry('  API.Attio.COM.  ')).toEqual({ ok: true, host: 'api.attio.com' })
    expect(normalizeHostEntry('bücher.example')).toEqual({ ok: true, host: 'xn--bcher-kva.example' })
  })

  it.each([
    ['https://api.example.com', 'without https://'],
    ['api.example.com/v1', 'without a path'],
    ['user@api.example.com', 'without a user name'],
    ['api.example.com:8443', 'leave out the port'],
    ['*.example.com', 'wildcards'],
    ['10.0.0.1', 'IP addresses'],
    ['printer.local', 'local and internal'],
  ])('refuses %s, keeping it in the field to fix', (entry, reason) => {
    const result = normalizeHostEntry(entry)
    expect(result).toMatchObject({ ok: false, secret: false })
    if (!result.ok) {
      expect(result.reason).toContain(reason)
      expect(result.reason).not.toContain(entry)
    }
  })

  it('clears a refused entry without a dot: a host always has one, a short key never does', () => {
    expect(normalizeHostEntry('localhost')).toMatchObject({ ok: false, secret: true })
    expect(normalizeHostEntry('[::1]')).toMatchObject({ ok: false, secret: true })
  })
})

describe('helpers', () => {
  it('splits on commas, spaces and new lines', () => {
    expect(splitHostEntries(' a.com, b.com\nc.com;d.com ')).toEqual(['a.com', 'b.com', 'c.com', 'd.com'])
  })

  it('holds the server limit', () => {
    expect(MAX_ALLOWED_HOSTS).toBe(20)
  })

  it('has no unpinned deadline until one is scheduled', () => {
    expect(UNPINNED_REFUSED_FROM).toBeNull()
  })

  it('warns about unpinned keys without a date while none is scheduled', () => {
    expect(unpinnedNotice(null)).toBe('Unpinned — keys without allowed hosts will stop working in a future release.')
  })

  it('dates the warning once a deadline is set', () => {
    expect(unpinnedDeadlineLabel('2027-01-20T00:00:00Z')).toBe('20 Jan 2027')
    expect(unpinnedNotice('2027-01-20T00:00:00Z')).toBe('Unpinned — add allowed hosts by 20 Jan 2027, when keys without them stop working.')
  })
})
