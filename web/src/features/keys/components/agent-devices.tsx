import { useQuery, useMutation } from '@tanstack/react-query'
import { Monitor, Laptop, LogOut } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Button } from '@/components/ui/button'
import { getLoginSessions, revokeLoginSession } from '@/features/profile/api'

import { heading, panel } from './agent-usage'

function deviceName(ua: string) {
  let platform = 'NovaPath'
  if (/Windows/i.test(ua)) platform = 'Windows'
  else if (/Macintosh|Mac OS/i.test(ua)) platform = 'macOS'
  else if (/Linux/i.test(ua)) platform = 'Linux'
  const version = /NovaPath[ /]([\w.-]+)/i.exec(ua)?.[1]
  return platform + (version ? ' · NovaPath ' + version : '')
}

export function AgentDevices({ userId }: { userId: number | undefined }) {
  const { t } = useTranslation()
  const sessions = useQuery({
    queryKey: ['agent-devices', userId],
    retry: false,
    gcTime: 0,
    queryFn: async () => {
      const result = await getLoginSessions()
      if (!result.success || !result.data) throw new Error(result.message)
      return result.data
        .filter(
          (s) =>
            s.login_method === 'agent_desktop' &&
            s.expires_at > Date.now() / 1000
        )
        .sort((a, b) => b.last_active_at - a.last_active_at)
    },
  })
  const revoke = useMutation({
    mutationFn: async (sid: string) => {
      const res = await revokeLoginSession(sid)
      if (!res.success) throw new Error(res.message)
    },
    onSuccess: () => toast.success(t('Device signed out')),
    onError: () => toast.error(t('Unable to sign out. Check the device list.')),
    onSettled: async () => {
      await sessions.refetch()
    },
  })
  return (
    <section
      className={`${panel} flex flex-wrap items-center gap-x-5 gap-y-2 px-4 py-4 sm:px-5`}
    >
      <h3 className={`${heading} text-sm`}>
        <Monitor className='size-4 text-sky-600 dark:text-sky-400' />
        {t('Login devices')}
      </h3>
      {sessions.isPending && <p role='status'>{t('Loading...')}</p>}
      {sessions.isError && (
        <Button variant='outline' onClick={() => void sessions.refetch()}>
          {t('Retry')}
        </Button>
      )}
      {sessions.isSuccess && sessions.data.length === 0 && (
        <p className='text-muted-foreground text-sm sm:border-s sm:ps-5'>
          {t('No active desktop sessions')}
        </p>
      )}
      {sessions.isSuccess &&
        sessions.data.map((s) => {
          const name = deviceName(s.user_agent)
          return (
            <div
              key={s.sid}
              className='flex w-full flex-wrap items-center justify-between gap-3 border-t pt-4 text-sm'
            >
              <div className='flex min-w-0 gap-3'>
                <Laptop className='text-muted-foreground mt-1 size-5 shrink-0' />
                <div className='min-w-0 break-words'>
                  <p className='font-medium'>
                    {name} · {s.ip}
                  </p>
                  <details className='text-muted-foreground mt-1 text-xs'>
                    <summary className='cursor-pointer'>
                      {t('Last refresh')} ·{' '}
                      {new Date(1000 * s.last_active_at).toLocaleString()}
                    </summary>
                    {t('Login time')} ·{' '}
                    {new Date(1000 * s.created_at).toLocaleString()}
                    <br />
                    {t('Expires at')} ·{' '}
                    {new Date(1000 * s.expires_at).toLocaleString()}
                  </details>
                </div>
              </div>
              <Button
                size='sm'
                variant='outline'
                disabled={revoke.isPending}
                onClick={() => {
                  if (
                    window.confirm(
                      `${name} · ${s.ip}\n${t(
                        'Sign out this device? It will need to sign in again.'
                      )}`
                    )
                  ) {
                    revoke.mutate(s.sid)
                  }
                }}
              >
                <LogOut />
                {t('Sign out')}
              </Button>
            </div>
          )
        })}
    </section>
  )
}
