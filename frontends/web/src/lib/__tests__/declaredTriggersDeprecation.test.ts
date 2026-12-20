// @vitest-environment node
import { describe, expect, it } from 'vitest'

import { deprecationOf, describeDeclaredSource, enabledByDefault, newDeclaredTrigger, type DeclaredTrigger } from '../declaredTriggers'

// The on-call built-in's two triggers: platform events, and the Alertmanager
// webhook it replaced, kept for the activations made of it.
const platform = newDeclaredTrigger({
  name: 'platform-events',
  source: { case: 'integration', value: { integration: 'reliant_cloud', events: ['alert.firing', 'issue.new'] } } as NonNullable<DeclaredTrigger['source']>,
})
const alertmanager = {
  ...newDeclaredTrigger({ name: 'alertmanager', source: { case: 'webhook', value: { source: 'alerting' } } as NonNullable<DeclaredTrigger['source']> }),
  deprecated: 'Alerts now arrive as Reliant Cloud platform events.',
  replacedBy: 'platform-events',
} as DeclaredTrigger

const names = (ts: DeclaredTrigger[]) => ts.map((t) => t.name)

describe('deprecated declared triggers', () => {
  it('reads deprecated and replaced_by', () => {
    expect(deprecationOf(alertmanager)).toEqual({ message: 'Alerts now arrive as Reliant Cloud platform events.', replacedBy: 'platform-events' })
    expect(deprecationOf(platform)).toBeUndefined()
  })

  it('enables what the server enables by default', () => {
    const declared = [platform, alertmanager]
    expect(names(enabledByDefault(declared, []))).toEqual(['platform-events'])
    expect(names(enabledByDefault(declared, [{ workflowTrigger: 'alertmanager' }]))).toEqual(['alertmanager'])
    expect(names(enabledByDefault(declared, [{ workflowTrigger: 'platform-events' }]))).toEqual(['platform-events'])
    expect(names(enabledByDefault(declared, [{ workflowTrigger: 'alertmanager' }, { workflowTrigger: 'platform-events' }]))).toEqual(['platform-events'])
  })

  it('names the Alertmanager source as such', () => {
    expect(describeDeclaredSource(alertmanager, () => '')).toBe("Your organization's alerts (Alertmanager)")
  })
})
