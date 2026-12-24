import { renderHook } from '@testing-library/react'
import i18next from 'i18next'
import { expect, test } from 'vitest'

import { useSidebarData } from '../use-sidebar-data'

test('personal navigation lists profile, statements and wallet in order', () => {
  const { result } = renderHook(() => useSidebarData())
  const items = result.current.navGroups.find(
    (group) => group.id === 'personal'
  )?.items
  expect(items?.map((item) => item.title)).toEqual([
    i18next.t('Profile'),
    i18next.t('Billing statements'),
    i18next.t('Wallet'),
  ])
  expect(items?.map((item) => ('url' in item ? item.url : null))).toEqual([
    '/profile',
    '/billing',
    '/wallet',
  ])
})

test('the console presents Agent settings immediately after API keys', () => {
  const { result } = renderHook(() => useSidebarData())
  const links =
    result.current.navGroups
      .find((group) => group.id === 'general')
      ?.items.map((item) => ('url' in item ? item.url : null)) ?? []
  const index = links.indexOf('/keys')
  expect(links.slice(index, index + 2)).toEqual(['/keys', '/agent-settings'])
})
