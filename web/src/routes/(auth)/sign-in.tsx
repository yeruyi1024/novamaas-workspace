/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { createFileRoute, redirect } from '@tanstack/react-router'
import { z } from 'zod'

import {
  desktopLoginParams,
  rememberDesktopLogin,
} from '@/features/auth/lib/agent-login'
import { sanitizeAuthRedirect } from '@/features/auth/lib/auth-redirect'
import { SignIn } from '@/features/auth/sign-in'
import { useAuthStore } from '@/stores/auth-store'

const searchSchema = z.object({
  redirect: z.string().optional(),
  source: z.string().optional().catch(undefined),
  electronLogin: z.string().optional().catch(undefined),
  redirect_uri: z.string().optional().catch(undefined),
  state: z.coerce.string().optional(),
})

export const Route = createFileRoute('/(auth)/sign-in')({
  component: SignIn,
  validateSearch: searchSchema,
  beforeLoad: async ({ search, location, preload }) => {
    const { auth } = useAuthStore.getState()

    // NovaPath returns here after its loopback callback has accepted the code.
    // This marker controls presentation only. It never establishes a session.
    if (
      search.source === 'electron' &&
      search.electronLogin === 'success' &&
      search.redirect_uri === undefined &&
      search.state === undefined
    ) {
      if (!preload) rememberDesktopLogin(null)
      return { desktop: null, returnedToAgent: true }
    }
    const desktop = desktopLoginParams(location.href)
    if (!preload) rememberDesktopLogin(auth.user ? null : desktop)
    if (desktop) return { desktop: Object.fromEntries(desktop) }

    if (auth.user) {
      const target =
        sanitizeAuthRedirect(search?.redirect, window.location.origin) ??
        '/dashboard'
      throw redirect({ href: target, replace: true })
    }
    return { desktop: null }
  },
})
