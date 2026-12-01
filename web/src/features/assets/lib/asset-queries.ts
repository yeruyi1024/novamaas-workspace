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
import type { QueryClient } from '@tanstack/react-query'

// Views that list or count assets: the library and its dialogs ('assets',
// 'groups', 'owners', 'purge-preview') and the asset sync management page
// ('admin'). Signed preview URLs and access keys do not change with assets.
const ASSET_VIEW_NAMESPACES = new Set([
  'assets',
  'groups',
  'owners',
  'purge-preview',
  'admin',
])

/**
 * Refreshes every view that lists or counts assets after assets change,
 * including the resource account cards in system settings.
 */
export function invalidateAssetViews(queryClient: QueryClient) {
  return Promise.all([
    queryClient.invalidateQueries({
      queryKey: ['asset-library'],
      predicate: (query) =>
        ASSET_VIEW_NAMESPACES.has(String(query.queryKey[1])),
    }),
    queryClient.invalidateQueries({
      queryKey: ['storage', 'asset-library-connections'],
    }),
  ])
}
