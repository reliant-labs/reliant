/**
 * PasswordInput — the shared password field behind "Save your account"
 * (/upgrade and the billing pop-up), the sign-in screen and the forge auth
 * screens.
 *
 * Pinned here (REL-44): an empty field must not look filled in or failed.
 * Eight grey bullets as placeholder text read as a password already typed, and
 * five red crosses under an empty field read as an error nobody made yet. The
 * requirements stay visible as a neutral guide until something is typed; from
 * then on each one is marked met or unmet.
 */
import { render, screen, fireEvent } from '@testing-library/react'
import { useState } from 'react'
import { describe, expect, it } from 'vitest'
import { ConfirmPasswordInput, PasswordInput } from '../PasswordInput'

function Harness() {
  const [password, setPassword] = useState('')
  const [confirm, setConfirm] = useState('')
  return (
    <>
      <PasswordInput value={password} onChange={setPassword} />
      <ConfirmPasswordInput value={confirm} password={password} onChange={setConfirm} />
    </>
  )
}

const rowsIn = (state: string) => document.querySelectorAll(`[data-requirement-state="${state}"]`)

describe('PasswordInput', () => {
  it('shows an empty field as empty: no placeholder and no failed marks', () => {
    render(<Harness />)

    expect(screen.getByLabelText('Password')).not.toHaveAttribute('placeholder')
    expect(screen.getByLabelText('Confirm Password')).not.toHaveAttribute('placeholder')

    // Every requirement is listed, none of them judged yet.
    expect(screen.getByText('At least 8 characters')).toBeInTheDocument()
    expect(rowsIn('pending')).toHaveLength(5)
    expect(rowsIn('unmet')).toHaveLength(0)
    expect(document.querySelectorAll('svg.lucide-x')).toHaveLength(0)
  })

  it('marks the requirements a weak password fails once something is typed', () => {
    render(<Harness />)

    fireEvent.change(screen.getByLabelText('Password'), { target: { value: 'abc' } })

    expect(rowsIn('pending')).toHaveLength(0)
    expect(rowsIn('met')).toHaveLength(1)
    expect(rowsIn('unmet')).toHaveLength(4)
    expect(document.querySelectorAll('svg.lucide-x')).toHaveLength(4)
    expect(
      screen.getByText('Contains lowercase letter').closest('[data-requirement-state]'),
    ).toHaveAttribute('data-requirement-state', 'met')
  })

  it('marks every requirement met for a strong password', () => {
    render(<Harness />)

    fireEvent.change(screen.getByLabelText('Password'), { target: { value: 'Abcdef1!x' } })

    expect(rowsIn('met')).toHaveLength(5)
    expect(document.querySelectorAll('svg.lucide-x')).toHaveLength(0)
  })

  it('keeps a placeholder a caller passes on purpose', () => {
    render(<PasswordInput value="" onChange={() => {}} placeholder="Your password" />)

    expect(screen.getByLabelText('Password')).toHaveAttribute('placeholder', 'Your password')
  })
})
