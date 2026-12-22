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
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'

import { SectionPageLayout } from '@/components/layout'
import { Button } from '@/components/ui/button'
import { useAuthStore } from '@/stores/auth-store'

import { ensureAgentSettings } from './api'
import { KeyEditor } from './components/api-keys-mutate-drawer'

export function AgentSettingsPage() {
  const { t } = useTranslation()
  const userId = useAuthStore((s) => s.auth.user?.id)
  const client = useQueryClient()
  const queryKey = ['agent-settings', userId]
  const settings = useQuery({
    queryKey,
    queryFn: ensureAgentSettings,
    retry: false,
    refetchOnWindowFocus: false,
    gcTime: 0,
  })
  return (
    <SectionPageLayout>
      <SectionPageLayout.Title>{t('Agent Settings')}</SectionPageLayout.Title>
      <SectionPageLayout.Content>
        {settings.isPending && <p role='status'>{t('Loading...')}</p>}
        {settings.isError && (
          <div role='alert'>
            {t('Failed to load Agent settings')}{' '}
            <Button variant='outline' onClick={() => void settings.refetch()}>
              {t('Retry')}
            </Button>
          </div>
        )}
        {settings.isSuccess && (
          <KeyEditor
            key={userId}
            settings={settings.data}
            onSaved={(data) => client.setQueryData(queryKey, data)}
          />
        )}
      </SectionPageLayout.Content>
    </SectionPageLayout>
  )
}
