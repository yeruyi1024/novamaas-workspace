import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  createMemoryHistory,
  createRouter,
  createRootRouteWithContext,
  createRoute,
  RouterProvider,
} from '@tanstack/react-router'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, test, vi } from 'vitest'

import { ThemeProvider } from '@/context/theme-provider'
import { api } from '@/lib/api'
import { Route as signIn } from '@/routes/(auth)/sign-in'
import { useAuthStore } from '@/stores/auth-store'

afterEach(() => {
  useAuthStore.getState().auth.reset()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  sessionStorage.clear()
  localStorage.clear()
})

test.each([true, false])(
  'existing sign-in page authorizes the desktop callback with an existing session: %s',
  async (signedIn) => {
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Infinity } },
    })
    queryClient.setQueryData(['status'], { password_login_enabled: true })
    const user = { id: 42, username: 'Lin', role: 1 }
    if (signedIn) useAuthStore.getState().auth.setUser(user)
    useAuthStore.getState().auth.setBootstrapState('complete')
    const params = {
      source: 'electron',
      redirect_uri: 'http://127.0.0.1:41720/auth/callback?return_to=home',
      state: 'test-state',
    }
    const callback =
      'http://127.0.0.1:41720/auth/callback?return_to=home&code=temporary&state=test-state'
    const replace = vi.fn()
    const browser = Object.create(window)
    Object.defineProperty(browser, 'location', {
      value: { origin: window.location.origin, replace },
    })
    vi.stubGlobal('window', browser)
    vi.spyOn(api, 'get').mockResolvedValue({
      data: { success: true, data: { status: true } },
    })
    const post = vi
      .spyOn(api, 'post')
      .mockResolvedValue({ data: { success: true, data: { callback } } })
    if (!signedIn) {
      post.mockResolvedValueOnce({
        data: {
          success: true,
          data: {
            user,
            access_token: 'web',
            token_type: 'Bearer',
            access_expires_at: 2000000000,
            session: {
              sid: 'session',
              current: true,
              login_method: 'password',
              ip: '127.0.0.1',
              user_agent: 'web',
              created_at: 1,
              last_active_at: 1,
              expires_at: 2000000000,
            },
          },
        },
      })
    }
    const root = createRootRouteWithContext<{ queryClient: QueryClient }>()()
    const auth = createRoute({ getParentRoute: () => root, id: '(auth)' })
    const login = createRoute({
      getParentRoute: () => auth,
      path: '/sign-in',
      component: signIn.options.component,
      validateSearch: signIn.options.validateSearch,
    })
    Object.assign(login.options, { beforeLoad: signIn.options.beforeLoad })
    const routeTree = root.addChildren([auth.addChildren([login])])
    const router = createRouter({
      routeTree,
      context: { queryClient },
      history: createMemoryHistory({
        initialEntries: [`/sign-in?${new URLSearchParams(params)}`],
      }),
    })
    await router.load()
    render(
      <QueryClientProvider client={queryClient}>
        <ThemeProvider>
          <RouterProvider router={router} />
        </ThemeProvider>
      </QueryClientProvider>
    )
    const events = userEvent.setup()
    if (!signedIn) {
      await events.type(
        await screen.findByLabelText('Username, Email or Phone Number'),
        'Lin'
      )
      await events.type(screen.getByLabelText('Password'), 'password123')
      await events.click(screen.getByRole('button', { name: 'Sign in' }))
    }
    const button = await screen.findByRole('button', {
      name: 'Authorize novapath',
    })
    expect(post).not.toHaveBeenCalledWith(
      '/api/agent/authorize',
      expect.anything()
    )
    await events.click(button)
    await waitFor(() => expect(replace).toHaveBeenCalledWith(callback))
    expect(post).toHaveBeenCalledWith('/api/agent/authorize', params)
    queryClient.clear()
  }
)

test('a successful Electron return attempts to close and offers a manual fallback instead of authorizing again', async () => {
  const close = vi.spyOn(window, 'close').mockImplementation(() => {})
  const client = new QueryClient()
  const root = createRootRouteWithContext<{ queryClient: QueryClient }>()()
  const auth = createRoute({ getParentRoute: () => root, id: '(auth)' })
  const login = createRoute({
    getParentRoute: () => auth,
    path: '/sign-in',
    component: signIn.options.component,
    validateSearch: signIn.options.validateSearch,
  })
  Object.assign(login.options, { beforeLoad: signIn.options.beforeLoad })
  const router = createRouter({
    routeTree: root.addChildren([auth.addChildren([login])]),
    context: { queryClient: client },
    history: createMemoryHistory({
      initialEntries: ['/sign-in?source=electron&electronLogin=success'],
    }),
  })
  await router.load()
  render(
    <QueryClientProvider client={client}>
      <ThemeProvider>
        <RouterProvider router={router} />
      </ThemeProvider>
    </QueryClientProvider>
  )
  await waitFor(() => expect(close).toHaveBeenCalled())
  expect(
    screen.getByText('Return to NovaPath. You can close this tab.')
  ).toBeVisible()
  expect(
    screen.queryByRole('button', { name: 'Authorize novapath' })
  ).toBeNull()
  client.clear()
})
