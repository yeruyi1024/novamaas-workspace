import { afterEach, expect, test, vi } from 'vitest'

import {
  desktopLoginParams,
  rememberDesktopLogin,
  takeDesktopLoginPath,
} from './agent-login'

const params = new URLSearchParams({
  source: 'electron',
  redirect_uri:
    'http://127.0.0.1:41802/auth/callback?return_to=https%3A%2F%2Flocalhost%2Fdone',
  state: '00123+abc',
})

afterEach(() => {
  sessionStorage.clear()
  vi.useRealTimers()
})

test.each(['/sign-in?', '/sign-in#/login?'])(
  'preserves desktop callback and state across a login challenge at %s',
  (prefix) => {
    const pending = desktopLoginParams(prefix + params)
    expect(pending?.toString()).toBe(params.toString())
    rememberDesktopLogin(pending)
    expect(takeDesktopLoginPath()).toBe(`/sign-in?${params}`)
    expect(takeDesktopLoginPath()).toBeNull()
  }
)

test('only a source-only login requests the fixed desktop deep link', () => {
  expect(desktopLoginParams('/sign-in?source=electron')?.toString()).toBe(
    'source=electron'
  )
  for (const search of [
    '',
    'source=web',
    'source=electron&state=x',
    'source=electron&redirect_uri=bad',
    'source=electron&redirect_uri=https://example.org&state=x',
    'source=electron&redirect_uri=http://127.0.0.1:5555/other&state=x',
  ]) {
    expect(desktopLoginParams(`/sign-in?${search}`)).toBeNull()
  }
})

test('expired and cancelled desktop attempts do not change ordinary login navigation', () => {
  vi.useFakeTimers()
  rememberDesktopLogin(params)
  vi.advanceTimersByTime(11 * 60_000)
  expect(takeDesktopLoginPath()).toBeNull()
  rememberDesktopLogin(params)
  rememberDesktopLogin(null)
  expect(takeDesktopLoginPath()).toBeNull()
})
