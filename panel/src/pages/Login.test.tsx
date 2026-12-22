import { describe, it, expect, afterEach, vi } from 'vitest'
import { render, screen, fireEvent } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { Login } from './Login'
import { AuthProvider } from '../hooks/AuthContext'
import { content } from '../content'
import { jsonResponse, routeFetch } from '../test-utils/fetchRoutes'

// Through the real provider and API client: the status of the hub's answer has
// to reach the page.
async function signInAnswering(status: number, message: string) {
  routeFetch({
    'GET /api/v1/session': () => jsonResponse({ error: 'unauthorized' }, 401),
    'POST /api/v1/login': () => jsonResponse({ error: message }, status),
  })
  render(
    <MemoryRouter>
      <AuthProvider>
        <Login />
      </AuthProvider>
    </MemoryRouter>,
  )
  fireEvent.change(await screen.findByLabelText(/password/i), { target: { value: 'test-password' } })
  fireEvent.change(screen.getByLabelText(/totp/i), { target: { value: '000000' } })
  fireEvent.click(screen.getByRole('button', { name: /sign in/i }))
}

describe('Login', () => {
  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('says the login is locked when the hub answers 429', async () => {
    await signInAnswering(429, 'too many failed attempts; try again in 5m0s')
    expect(await screen.findByText(content.login.errorLocked)).toBeTruthy()
  })

  it('says the credentials are invalid on 401', async () => {
    await signInAnswering(401, 'invalid credentials')
    expect(await screen.findByText(content.login.errorGeneric)).toBeTruthy()
  })
})
