// @vitest-environment node
import { describe, expect, it } from 'vitest'
import * as yaml from 'js-yaml'
import { deserializeWorkflowFromYAML, serializeWorkflowToYAML } from '../workflow-serializer'

function roundTrip(budget: string): unknown {
  const workflow = deserializeWorkflowFromYAML(`
name: budget-test
nodes:
  - id: loop
    type: loop
    ref: builtin://agent
    budget: ${budget}
`)
  return yaml.load(serializeWorkflowToYAML(workflow))
}

describe('workflow budget round trips', () => {
  it.each(['max_cost', 'max_minute', 'max_tool_call'])(
    'rejects an unknown cap %s even beside valid caps',
    (key) => {
      expect(() => roundTrip(`{max_cost_usd: 5, ${key}: 2}`)).toThrow(`budget: unknown key "${key}"`)
    },
  )

  describe.each(['max_cost_usd', 'max_minutes', 'max_tool_calls'])('%s', (key) => {
    it.each(['true', 'false', 'null', '[]', '[5]', '{}', '{value: 5}', '.nan', '.inf', '', '""', '" "'])(
      'rejects unsupported cap value %s',
      (value) => {
        expect(() => roundTrip(`{${key}: ${value}}`)).toThrow(`budget.${key} must be`)
      },
    )

    it.each(['5', '0', '"{{ inputs.limit }}"'])('preserves cap value %s', (value) => {
      expect(roundTrip(`{${key}: ${value}}`)).toMatchObject({
        nodes: [{ budget: { [key]: yaml.load(value) } }],
      })
    })
  })

  it.each(['null', 'true', '5', '"limit"', '[]', '[5]'])(
    'rejects non-mapping budget %s',
    (value) => {
      expect(() => roundTrip(value)).toThrow('budget must be a mapping')
    },
  )

  it.each(['max_minutes', 'max_tool_calls'])('rejects fractional %s', (key) => {
    expect(() => roundTrip(`{${key}: 1.5}`)).toThrow(`budget.${key} must be an integer`)
  })

  it('preserves all caps together, including fractional costs', () => {
    expect(roundTrip('{max_cost_usd: 0.5, max_minutes: 10, max_tool_calls: 20}')).toMatchObject({
      nodes: [{ budget: { max_cost_usd: 0.5, max_minutes: 10, max_tool_calls: 20 } }],
    })
  })

  it('says how to write no cap', () => {
    expect(() => roundTrip('{max_cost_usd: }')).toThrow('0 is no cap')
  })

  it('preserves an empty budget mapping', () => {
    expect(roundTrip('{}')).toMatchObject({ nodes: [{ budget: {} }] })
  })
})
