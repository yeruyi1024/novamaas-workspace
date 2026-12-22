const pendingKey = 'novapath.desktop-login.v1'

// Keep the original query values (including numeric-looking state) across OAuth and OTP.
export function desktopLoginParams(href: string): URLSearchParams | null {
  const url = new URL(href, window.location.origin)
  const hash = url.hash
  const params =
    hash.includes('?') && !url.searchParams.has('source')
      ? new URLSearchParams(hash.slice(hash.indexOf('?') + 1))
      : url.searchParams
  if (
    params.get('source') !== 'electron' ||
    params.getAll('source').length !== 1
  ) {
    return null
  }
  const result = new URLSearchParams({ source: 'electron' })
  if (!params.has('redirect_uri') && !params.has('state')) return result
  const uri = params.get('redirect_uri')
  const state = params.get('state')
  if (
    !uri ||
    !state?.trim() ||
    params.getAll('redirect_uri').length !== 1 ||
    params.getAll('state').length !== 1
  ) {
    return null
  }
  try {
    const callback = new URL(uri)
    if (
      callback.protocol !== 'http:' ||
      callback.hostname !== '127.0.0.1' ||
      callback.pathname !== '/auth/callback' ||
      !callback.port ||
      callback.username ||
      callback.password ||
      callback.hash ||
      callback.searchParams.has('code') ||
      callback.searchParams.has('state')
    ) {
      return null
    }
  } catch {
    return null
  }
  result.set('redirect_uri', uri)
  result.set('state', state)
  return result
}

export function rememberDesktopLogin(params: URLSearchParams | null) {
  try {
    if (!params) {
      sessionStorage.removeItem(pendingKey)
      return
    }
    sessionStorage.setItem(
      pendingKey,
      JSON.stringify({
        query: params.toString(),
        expires: Date.now() + 10 * 60_000,
      })
    )
  } catch {
    // Browser storage may be unavailable. Ordinary sign-in must still work.
  }
}

export function takeDesktopLoginPath(): string | null {
  try {
    const raw = sessionStorage.getItem(pendingKey)
    if (!raw) return null
    sessionStorage.removeItem(pendingKey)
    const { query, expires } = JSON.parse(raw)
    if (
      typeof query !== 'string' ||
      typeof expires !== 'number' ||
      expires <= Date.now()
    ) {
      return null
    }
    const params = desktopLoginParams(`/sign-in?${query}`)
    return params ? `/sign-in?${params.toString()}` : null
  } catch {
    return null
  }
}
