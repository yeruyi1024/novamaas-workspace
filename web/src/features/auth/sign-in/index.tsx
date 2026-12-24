import { useMutation } from '@tanstack/react-query'
import { Link, useSearch, useRouteContext } from '@tanstack/react-router'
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
import { useEffect } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { useStatus } from '@/hooks/use-status'
import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { AuthLayout } from '../auth-layout'
import { TermsFooter } from '../components/terms-footer'
import { SignInShowcase } from './components/sign-in-showcase'
import { UserAuthForm } from './components/user-auth-form'

export function SignIn() {
  const { t } = useTranslation()
  const context = useRouteContext({ from: '/(auth)/sign-in' })
  const returned = 'returnedToAgent' in context && context.returnedToAgent
  useEffect(() => {
    if (returned) window.close()
  }, [returned])
  if (returned) {
    return (
      <main className='grid min-h-svh place-items-center p-6'>
        <div
          role='status'
          className='bg-card max-w-sm rounded-2xl border p-8 text-center shadow-sm'
        >
          <h1 className='mb-2 text-xl font-semibold'>NovaPath</h1>
          <p className='text-muted-foreground text-sm'>
            {t('Return to NovaPath. You can close this tab.')}
          </p>
        </div>
      </main>
    )
  }
  return <SignInForm />
}

function SignInForm() {
  const { t } = useTranslation()
  const { redirect } = useSearch({ from: '/(auth)/sign-in' })
  const { status } = useStatus()
  const { desktop } = useRouteContext({ from: '/(auth)/sign-in' })
  const user = useAuthStore((state) => state.auth.user)
  const authorization = useMutation({
    mutationFn: async () => {
      const response = await api.post<{
        success: boolean
        data?: { callback: string }
      }>('/api/agent/authorize', desktop)
      if (!response.data.success || !response.data.data?.callback) {
        throw new Error('Desktop authorization failed')
      }
      return response.data.data.callback
    },
    onSuccess: (callback) => window.location.replace(callback),
  })
  if (desktop && user) {
    return (
      <AuthLayout showcase={<SignInShowcase />}>
        <div className='flex flex-col gap-4'>
          <h1 className='text-2xl font-semibold'>{t('Sign in to novapath')}</h1>
          <p>
            {t('Allow novapath to use the models and balance of {{account}}?', {
              account: user.display_name || user.username,
            })}
          </p>
          {authorization.isError && (
            <p role='alert' className='text-destructive'>
              {t('Something went wrong!')}
            </p>
          )}
          <Button
            disabled={authorization.isPending}
            onClick={() => authorization.mutate()}
          >
            {t('Authorize novapath')}
          </Button>
          <Link
            to='/dashboard'
            replace
            className='text-center text-sm underline'
          >
            {t('Cancel')}
          </Link>
        </div>
      </AuthLayout>
    )
  }
  const hasLegalFooter = Boolean(
    status?.user_agreement_enabled || status?.privacy_policy_enabled
  )

  return (
    <AuthLayout showcase={<SignInShowcase />}>
      <div className='flex flex-col'>
        <header className='flex flex-col gap-2.5'>
          <h1 className='text-2xl leading-tight font-semibold tracking-[-0.025em] sm:text-3xl'>
            {desktop ? t('Sign in to novapath') : t('Welcome back!')}
          </h1>
          {!status?.self_use_mode_enabled &&
          status?.register_enabled !== false ? (
            <p className='text-muted-foreground text-sm leading-6'>
              {t("Don't have an account?")}{' '}
              <Link
                to='/sign-up'
                className='text-foreground decoration-border hover:text-primary font-medium underline underline-offset-4 transition-colors'
              >
                {t('Sign up')}
              </Link>
              .
            </p>
          ) : null}
        </header>

        <UserAuthForm redirectTo={redirect} className='mt-7' />

        {hasLegalFooter ? (
          <div className='border-border/70 mt-7 border-t pt-5'>
            <TermsFooter
              variant='sign-in'
              status={status}
              className='text-center leading-5'
            />
          </div>
        ) : null}
      </div>
    </AuthLayout>
  )
}
