import { useEffect, useMemo, useRef, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { BookOpen, CornerDownLeft, Search, Store, X } from 'lucide-react'
import { api } from '@/api/client'
import type { CatalogAssetListItem, GlossaryTerm, MarketplaceProductCard } from '@/api/client'
import { Badge } from '@/components/ui'
import { NAV_PERMS, useHasAnyPermission } from '@/hooks/auth'
import { useDebouncedValue } from '@/hooks/use-debounced-value'
import { certificationBadgeClass, domainBadgeClass, glossaryStatusBadgeClass, piiBadgeClass, qualityStatusBadgeClass, typeBadgeClass } from '@/lib/badges'

interface PaletteItem {
  id: string
  group: 'Data Products' | 'Assets' | 'Glossary'
  label: string
  sublabel: string
  to: string
  render: () => React.ReactNode
}

export function CommandPalette({ open, onClose }: { open: boolean; onClose: () => void }) {
  const navigate = useNavigate()
  const [query, setQuery] = useState('')
  const [activeIndex, setActiveIndex] = useState(0)
  const inputRef = useRef<HTMLInputElement | null>(null)
  const debounced = useDebouncedValue(query.trim(), 250)
  const enabled = open && debounced.length > 0
  const canMarketplace = useHasAnyPermission(NAV_PERMS.marketplace)
  const canExplore = useHasAnyPermission(NAV_PERMS.explore)
  const canGlossary = useHasAnyPermission(NAV_PERMS.glossary)

  const products = useQuery({
    queryKey: ['palette-products', debounced],
    queryFn: ({ signal }) => api.marketplaceProducts({ q: debounced, page_size: 5 }, signal),
    enabled: enabled && canMarketplace,
    placeholderData: keepPreviousData,
    retry: false,
  })
  const assets = useQuery({
    queryKey: ['palette-assets', debounced],
    queryFn: ({ signal }) => api.catalogAssets({ q: debounced, limit: 6 }, signal),
    enabled: enabled && canExplore,
    placeholderData: keepPreviousData,
    retry: false,
  })
  const terms = useQuery({
    queryKey: ['palette-terms', debounced],
    queryFn: ({ signal }) => api.glossaryTerms({ q: debounced, limit: 5 }, signal),
    enabled: enabled && canGlossary,
    placeholderData: keepPreviousData,
    retry: false,
  })

  useEffect(() => {
    if (open) {
      setQuery('')
      setActiveIndex(0)
      window.setTimeout(() => inputRef.current?.focus(), 30)
    }
  }, [open])

  const items = useMemo<PaletteItem[]>(() => {
    const out: PaletteItem[] = []
    for (const p of (products.data?.items ?? []) as MarketplaceProductCard[]) {
      out.push({
        id: `product-${p.id}`,
        group: 'Data Products',
        label: p.title,
        sublabel: p.subtitle || p.listing_name,
        to: `/marketplace/${encodeURIComponent(p.slug)}`,
        render: () => (
          <div className="min-w-0 flex-1">
            <div className="flex items-center gap-1.5">
              <Store className="h-3.5 w-3.5 text-emerald-600" />
              <span className="truncate text-sm font-medium">{p.title}</span>
              {p.domain_slug && <Badge variant="palette" className={`${domainBadgeClass(p.domain_slug)} !px-1.5 !py-0 !text-[10px]`}>{p.domain_name || p.domain_slug}</Badge>}
              {p.dq_overall_score_pct != null && (
                <Badge variant="palette" className={`${qualityStatusBadgeClass(p.dq_status)} !px-1.5 !py-0 !text-[10px]`}>
                  DQ {p.dq_overall_score_pct.toFixed(0)}%
                </Badge>
              )}
            </div>
            <div className="truncate text-[11px] text-slate-500">{p.subtitle || `${p.asset_count} assets`}</div>
          </div>
        ),
      })
    }
    for (const a of (assets.data?.assets ?? []) as CatalogAssetListItem[]) {
      out.push({
        id: `asset-${a.id}`,
        group: 'Assets',
        label: a.name,
        sublabel: a.asset_key,
        to: `/table/${encodeURIComponent(a.asset_key)}/schema`,
        render: () => (
          <div className="min-w-0 flex-1">
            <div className="flex items-center gap-1.5">
              <span className="truncate text-sm font-medium">{a.name}</span>
              <Badge variant="palette" className={`${typeBadgeClass(a.asset_type)} !px-1.5 !py-0 !text-[10px]`}>{a.asset_type}</Badge>
              {a.domain_slug && <Badge variant="palette" className={`${domainBadgeClass(a.domain_slug)} !px-1.5 !py-0 !text-[10px]`}>{a.domain_name || a.domain_slug}</Badge>}
              {a.has_pii && <Badge variant="palette" className={`${piiBadgeClass} !px-1.5 !py-0 !text-[10px]`}>PII</Badge>}
              {a.certification_status && a.certification_status !== 'none' && (
                <Badge variant="palette" className={`${certificationBadgeClass(a.certification_status)} !px-1.5 !py-0 !text-[10px]`}>{a.certification_status}</Badge>
              )}
            </div>
            <div className="truncate font-mono text-[11px] text-slate-500">{a.asset_key}</div>
          </div>
        ),
      })
    }
    for (const t of (terms.data?.terms ?? []) as GlossaryTerm[]) {
      out.push({
        id: `term-${t.id}`,
        group: 'Glossary',
        label: t.name,
        sublabel: t.slug,
        to: `/glossary/${t.id}`,
        render: () => (
          <div className="min-w-0 flex-1">
            <div className="flex items-center gap-1.5">
              <BookOpen className="h-3.5 w-3.5 text-slate-400" />
              <span className="truncate text-sm font-medium">{t.name}</span>
              <Badge variant="palette" className={`${glossaryStatusBadgeClass(t.status)} !px-1.5 !py-0 !text-[10px]`}>{t.status}</Badge>
              <Badge variant="palette" className={`${domainBadgeClass(t.domain_slug)} !px-1.5 !py-0 !text-[10px]`}>{t.domain_name || t.domain_slug}</Badge>
            </div>
            <div className="truncate text-[11px] text-slate-500">{t.definition}</div>
          </div>
        ),
      })
    }
    return out
  }, [products.data, assets.data, terms.data])

  useEffect(() => {
    setActiveIndex(0)
  }, [items.length])

  if (!open) return null

  const results = items
  const goTo = (item: PaletteItem) => {
    onClose()
    navigate(item.to)
  }
  const submitQuery = () => {
    if (!query.trim()) return
    onClose()
    const encoded = encodeURIComponent(query.trim())
    if (canExplore) navigate(`/explore?q=${encoded}`)
    else if (canMarketplace) navigate(`/marketplace?q=${encoded}`)
    else if (canGlossary) navigate(`/glossary?q=${encoded}`)
  }
  const onKeyDown = (e: React.KeyboardEvent) => {
    if (e.key === 'ArrowDown') {
      e.preventDefault()
      setActiveIndex((i) => (results.length ? (i + 1) % results.length : 0))
    } else if (e.key === 'ArrowUp') {
      e.preventDefault()
      setActiveIndex((i) => (results.length ? (i - 1 + results.length) % results.length : 0))
    } else if (e.key === 'Enter') {
      e.preventDefault()
      if (results.length === 0) {
        submitQuery()
      } else {
        if (activeIndex === results.length) submitQuery()
        else if (results[activeIndex]) goTo(results[activeIndex])
      }
    } else if (e.key === 'Escape') {
      e.preventDefault()
      onClose()
    }
  }
  const isLoading = enabled && results.length === 0 && (products.isLoading || assets.isLoading || terms.isLoading)
  const isFetching = enabled && (products.isFetching || assets.isFetching || terms.isFetching)

  let flatIndex = 0
  let lastGroup = ''

  return (
    <div className="fixed inset-0 z-[90] flex items-start justify-center bg-black/40 p-4 pt-[12vh] backdrop-blur-sm" onClick={onClose}>
      <div
        className="w-full max-w-xl overflow-hidden rounded-xl border border-slate-200 bg-white shadow-2xl dark:border-slate-700 dark:bg-slate-900"
        onClick={(e) => e.stopPropagation()}
        onKeyDown={onKeyDown}
        role="dialog"
        aria-label="Command palette"
      >
        <div className="flex items-center gap-2 border-b border-slate-200 px-4 dark:border-slate-700">
          <Search className="h-4 w-4 shrink-0 text-slate-400" />
          <input
            ref={inputRef}
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder="Search assets and glossary terms…"
            className="h-12 flex-1 bg-transparent text-sm focus:outline-none"
            aria-label="Command palette search"
          />
          <button type="button" onClick={onClose} aria-label="Close" className="text-slate-400 hover:text-slate-700">
            <X className="h-4 w-4" />
          </button>
        </div>
        {isFetching && results.length > 0 && (
          <div className="h-0.5 w-full overflow-hidden bg-slate-100 dark:bg-slate-800">
            <div className="h-full w-1/3 animate-pulse bg-emerald-500" />
          </div>
        )}
        <div className="max-h-[55vh] overflow-y-auto p-2">
          {!query.trim() && (
            <p className="px-3 py-6 text-center text-sm text-slate-500">Type to search assets and glossary terms. Press Enter to search Discover.</p>
          )}
          {query.trim() && isLoading && <p className="px-3 py-6 text-center text-sm text-slate-500">Searching…</p>}
          {query.trim() && !isLoading && (
            <div className="space-y-1">
              {results.map((item) => {
                const showGroup = item.group !== lastGroup
                lastGroup = item.group
                const currentFlat = flatIndex++
                return (
                  <div key={item.id}>
                    {showGroup && (
                      <div className="px-3 pb-1 pt-2 text-[11px] font-semibold uppercase tracking-wide text-slate-400">{item.group}</div>
                    )}
                    <button
                      type="button"
                      onMouseEnter={() => setActiveIndex(currentFlat)}
                      onClick={() => goTo(item)}
                      className={`flex w-full items-center gap-2 rounded-md px-3 py-2 text-left transition-colors ${
                        activeIndex === currentFlat ? 'bg-emerald-50 dark:bg-emerald-900/30' : 'hover:bg-slate-50 dark:hover:bg-slate-800'
                      }`}
                    >
                      {item.render()}
                    </button>
                  </div>
                )
              })}
              {results.length === 0 && (
                <p className="px-3 py-4 text-center text-sm text-slate-500">No assets or glossary terms match “{query.trim()}”.</p>
              )}
            </div>
          )}
        </div>
        <div className="flex items-center justify-between border-t border-slate-200 px-4 py-2 text-[11px] text-slate-500 dark:border-slate-700">
          <span className="inline-flex items-center gap-1">
            <CornerDownLeft className="h-3 w-3" /> Search Discover for “{query.trim() || '…'}”
          </span>
          <span className="hidden sm:inline">↑↓ navigate · Enter open · Esc close</span>
        </div>
      </div>
    </div>
  )
}