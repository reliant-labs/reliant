import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'
import { EmailCodeForm } from '../EmailCodeForm'

describe('EmailCodeForm', () => {
  // userEvent.paste honours maxLength the way a browser does: with one set,
  // the last digit of "123 456" never reaches the field.
  it.each(['123456', '123 456', ' 123-456 ', 'Your code is 123456'])('takes the whole code from a pasted %j', async (pasted) => {
    const user = userEvent.setup()
    const onVerify = vi.fn().mockResolvedValue(undefined)
    render(<EmailCodeForm email="a@example.com" onVerify={onVerify} />)

    await user.click(screen.getByLabelText(/verification code/i))
    await user.paste(pasted)
    expect(screen.getByLabelText(/verification code/i)).toHaveValue('123456')

    await user.click(screen.getByRole('button', { name: /^continue$/i }))
    expect(onVerify).toHaveBeenCalledWith('123456')
  })

  it('gives the button back when verifying fails for want of an answer', async () => {
    const user = userEvent.setup()
    const unreachable = Object.assign(new Error('Load failed'), { name: 'AuthRetryableFetchError', status: 0 })
    render(<EmailCodeForm email="a@example.com" onVerify={vi.fn().mockRejectedValue(unreachable)} />)

    await user.type(screen.getByLabelText(/verification code/i), '123456')
    await user.click(screen.getByRole('button', { name: /^continue$/i }))

    expect(await screen.findByText(/couldn’t reach the sign-in service/i)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /^continue$/i })).toBeEnabled()
  })
})
