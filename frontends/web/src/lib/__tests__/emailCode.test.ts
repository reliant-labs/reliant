import { describe, expect, it } from 'vitest'
import { emailCodeFrom } from '../emailCode'

describe('emailCodeFrom', () => {
  it.each([
    ['123456', '123456'],
    ['123 456', '123456'],
    ['123-456', '123456'],
    [' 123456\n', '123456'],
    ['Your code is 123456', '123456'],
    ['1234567', '123456'],
    ['12', '12'],
    ['', ''],
  ])('reads %j as %j', (text, code) => {
    expect(emailCodeFrom(text)).toBe(code)
  })
})
