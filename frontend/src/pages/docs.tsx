import { useMemo, useState } from 'react'
import { useNavigate, useParams } from 'react-router-dom'
import {
  AlertTriangle,
  BookMarked,
  Check,
  CheckSquare,
  Clock,
  Copy,
  Info,
  Lightbulb,
  Search,
  Square,
} from 'lucide-react'
import {
  DOC_CATEGORIES,
  DOC_GUIDES,
  type DocCalloutTone,
  type DocCategory,
  type DocCodeTab,
  type DocGuide,
} from '@/content/docs'
import { SafeMarkdown } from '@/components/safe-markdown'
import { Badge, Button, Card, CardContent } from '@/components/ui'
import { useCopy } from '@/hooks/use-copy'
import { cn } from '@/lib/utils'

function CodePanel({
  label,
  language,
  code,
}: {
  label?: string
  language: string
  code: string
}) {
  const copy = useCopy()
  const [copied, setCopied] = useState(false)

  const handleCopy = () => {
    copy(code, label || 'Code snippet')
    setCopied(true)
    window.setTimeout(() => setCopied(false), 1800)
  }

  return (
    <div className="overflow-hidden rounded-lg border border-slate-200 bg-slate-950 text-slate-100 dark:border-slate-800">
      <div className="flex items-center justify-between border-b border-slate-800 bg-slate-900/90 px-3 py-1.5 text-[11px] text-slate-400">
        <span className="font-medium text-slate-300">{label || language.toUpperCase()}</span>
        <button
          type="button"
          onClick={handleCopy}
          className="inline-flex items-center gap-1 rounded px-2 py-0.5 text-[11px] font-medium text-slate-300 transition-colors hover:bg-slate-800 hover:text-white"
        >
          {copied ? <Check className="h-3 w-3 text-emerald-400" /> : <Copy className="h-3 w-3" />}
          {copied ? 'Copied' : 'Copy'}
        </button>
      </div>
      <pre className="overflow-x-auto p-3.5 font-mono text-xs leading-relaxed text-slate-100">
        <code>{code}</code>
      </pre>
    </div>
  )
}

function ProviderCodeTabs({ tabs }: { tabs: DocCodeTab[] }) {
  const [activeId, setActiveId] = useState(tabs[0]?.id ?? '')
  const active = tabs.find((t) => t.id === activeId) ?? tabs[0]
  if (!active) return null

  return (
    <div className="space-y-3">
      <div className="inline-flex flex-wrap gap-1 rounded-lg border border-slate-200 bg-slate-50 p-1 dark:border-slate-800 dark:bg-slate-900">
        {tabs.map((tab) => (
          <button
            key={tab.id}
            type="button"
            onClick={() => setActiveId(tab.id)}
            className={cn(
              'rounded-md px-3 py-1.5 text-xs font-medium transition-colors',
              tab.id === active.id
                ? 'bg-white text-slate-900 shadow-sm dark:bg-slate-800 dark:text-slate-100'
                : 'text-slate-600 hover:text-slate-900 dark:text-slate-400 dark:hover:text-slate-200',
            )}
          >
            {tab.label}
          </button>
        ))}
      </div>

      <div className="space-y-3 rounded-lg border border-slate-200 bg-slate-50/50 p-4 dark:border-slate-800 dark:bg-slate-900/40">
        {active.summary && (
          <SafeMarkdown content={active.summary} />
        )}
        {active.steps && active.steps.length > 0 && (
          <ol className="list-decimal space-y-1.5 pl-5 text-sm text-slate-700 dark:text-slate-300">
            {active.steps.map((step, i) => (
              <li key={i}>
                <SafeMarkdown content={step} className="inline" />
              </li>
            ))}
          </ol>
        )}
        <CodePanel
          label={active.language === 'env' ? `${active.label} (.env)` : active.label}
          language={active.language}
          code={active.code}
        />
      </div>
    </div>
  )
}

function CalloutBox({ tone, title, body }: { tone: DocCalloutTone; title: string; body: string }) {
  const styles: Record<DocCalloutTone, string> = {
    info: 'border-sky-200 bg-sky-50/70 text-sky-900 dark:border-sky-900/70 dark:bg-sky-950/30 dark:text-sky-200',
    warning: 'border-amber-200 bg-amber-50/80 text-amber-900 dark:border-amber-900/70 dark:bg-amber-950/30 dark:text-amber-200',
    tip: 'border-emerald-200 bg-emerald-50/70 text-emerald-900 dark:border-emerald-900/70 dark:bg-emerald-950/30 dark:text-emerald-200',
  }
  const Icon = tone === 'warning' ? AlertTriangle : tone === 'tip' ? Lightbulb : Info
  return (
    <div className={cn('flex items-start gap-2.5 rounded-lg border px-3.5 py-3 text-sm', styles[tone])}>
      <Icon className="mt-0.5 h-4 w-4 shrink-0" />
      <div className="min-w-0 space-y-1">
        <div className="font-semibold">{title}</div>
        <p className="text-xs leading-relaxed opacity-90">{body}</p>
      </div>
    </div>
  )
}

function InteractiveChecklist({ guideSlug, items }: { guideSlug: string; items: string[] }) {
  const [checked, setChecked] = useState<Record<string, boolean>>({})
  const toggle = (key: string) => setChecked((prev) => ({ ...prev, [key]: !prev[key] }))
  const doneCount = items.filter((_, idx) => checked[`${guideSlug}:${idx}`]).length

  return (
    <div className="space-y-2 rounded-lg border border-slate-200 bg-slate-50/60 p-3.5 dark:border-slate-800 dark:bg-slate-900/40">
      <div className="flex items-center justify-between text-xs text-slate-500">
        <span className="font-medium text-slate-700 dark:text-slate-300">Verification Progress</span>
        <span className="tabular-nums font-medium">
          {doneCount}/{items.length} checked
        </span>
      </div>
      <div className="space-y-1.5">
        {items.map((item, idx) => {
          const key = `${guideSlug}:${idx}`
          const isDone = Boolean(checked[key])
          return (
            <button
              key={key}
              type="button"
              onClick={() => toggle(key)}
              className="flex w-full items-start gap-2 rounded-md px-2 py-1.5 text-left text-sm transition-colors hover:bg-white dark:hover:bg-slate-800/70"
            >
              {isDone ? (
                <CheckSquare className="mt-0.5 h-4 w-4 shrink-0 text-emerald-600" />
              ) : (
                <Square className="mt-0.5 h-4 w-4 shrink-0 text-slate-400" />
              )}
              <span className={cn('text-xs leading-relaxed', isDone ? 'text-slate-400 line-through' : 'text-slate-700 dark:text-slate-200')}>
                {item}
              </span>
            </button>
          )
        })}
      </div>
    </div>
  )
}

function guideMatchesQuery(guide: DocGuide, q: string): boolean {
  if (!q) return true
  const hay = [
    guide.title,
    guide.summary,
    guide.category,
    ...guide.tags,
    ...guide.sections.flatMap((s) => [s.title, s.body ?? '', s.callout?.title ?? '', s.callout?.body ?? '']),
  ]
    .join(' ')
    .toLowerCase()
  return hay.includes(q)
}

export default function DocsPage() {
  const { slug } = useParams<{ slug?: string }>()
  const navigate = useNavigate()
  const [search, setSearch] = useState('')
  const [category, setCategory] = useState<DocCategory | 'All'>('All')

  const filteredGuides = useMemo(() => {
    const q = search.trim().toLowerCase()
    return DOC_GUIDES.filter((g) => {
      if (category !== 'All' && g.category !== category) return false
      return guideMatchesQuery(g, q)
    })
  }, [search, category])

  const activeGuide = useMemo(() => {
    if (slug) {
      const exact = DOC_GUIDES.find((g) => g.slug === slug)
      if (exact) return exact
    }
    return filteredGuides[0] ?? DOC_GUIDES[0]
  }, [slug, filteredGuides])

  const selectGuide = (targetSlug: string) => {
    navigate(`/docs/${targetSlug}`)
    window.scrollTo({ top: 0, behavior: 'smooth' })
  }

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="flex items-center gap-2 text-2xl font-bold tracking-tight">
            <BookMarked className="h-6 w-6 text-emerald-600" /> Docs &amp; Tutorials
          </h1>
          <p className="text-sm text-slate-500">
            Setup guides, SSO/OIDC runbooks, connectors, PII compliance, local vector AI, and operations playbooks.
          </p>
        </div>
      </div>

      <div className="grid grid-cols-1 gap-5 lg:grid-cols-12">
        {/* Left guide navigator */}
        <div className="space-y-3 lg:col-span-4 xl:col-span-3">
          <div className="relative">
            <Search className="pointer-events-none absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-slate-400" />
            <input
              type="text"
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder="Search tutorials (SSO, Power BI, PII, Vector, Backup…)"
              aria-label="Search documentation"
              className="h-9 w-full rounded-md border border-slate-200 bg-white pl-9 pr-3 text-sm text-slate-900 placeholder:text-slate-400 focus:border-emerald-500 focus:outline-none dark:border-slate-700 dark:bg-slate-900 dark:text-slate-100"
            />
          </div>

          <div className="flex flex-wrap gap-1.5">
            {(['All', ...DOC_CATEGORIES] as const).map((cat) => (
              <button
                key={cat}
                type="button"
                onClick={() => setCategory(cat)}
                className={cn(
                  'rounded-full border px-2.5 py-1 text-xs font-medium transition-colors',
                  category === cat
                    ? 'border-emerald-600 bg-emerald-50 text-emerald-800 dark:border-emerald-500 dark:bg-emerald-950/40 dark:text-emerald-300'
                    : 'border-slate-200 bg-white text-slate-600 hover:bg-slate-50 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-400',
                )}
              >
                {cat}
              </button>
            ))}
          </div>

          <div className="space-y-2">
            {filteredGuides.length === 0 ? (
              <Card>
                <CardContent className="py-6 text-center text-xs text-slate-500">
                  No guides match “{search}”.
                  <div className="mt-2">
                    <Button size="sm" variant="outline" onClick={() => { setSearch(''); setCategory('All') }}>
                      Reset filter
                    </Button>
                  </div>
                </CardContent>
              </Card>
            ) : (
              filteredGuides.map((g) => {
                const isSelected = g.slug === activeGuide.slug
                return (
                  <button
                    key={g.slug}
                    type="button"
                    onClick={() => selectGuide(g.slug)}
                    className={cn(
                      'w-full rounded-lg border p-3.5 text-left transition-colors',
                      isSelected
                        ? 'border-emerald-500/70 bg-emerald-50/40 shadow-sm dark:border-emerald-600/60 dark:bg-emerald-950/20'
                        : 'border-slate-200 bg-white hover:border-slate-300 hover:bg-slate-50/70 dark:border-slate-800 dark:bg-slate-900 dark:hover:border-slate-700',
                    )}
                  >
                    <div className="flex items-center justify-between gap-2">
                      <Badge variant="secondary" className="text-[10px]">{g.category}</Badge>
                      <span className="inline-flex items-center gap-1 text-[11px] text-slate-400">
                        <Clock className="h-3 w-3" /> {g.readMinutes} min
                      </span>
                    </div>
                    <div className="mt-2 text-sm font-semibold text-slate-900 dark:text-slate-100">
                      {g.title}
                    </div>
                    <p className="mt-1 line-clamp-2 text-xs text-slate-500 dark:text-slate-400">
                      {g.summary}
                    </p>
                  </button>
                )
              })
            )}
          </div>
        </div>

        {/* Right article reader */}
        <div className="lg:col-span-8 xl:col-span-9">
          <Card>
            <CardContent className="space-y-6 p-6">
              <div className="border-b border-slate-200 pb-5 dark:border-slate-800">
                <div className="flex flex-wrap items-center gap-2">
                  <Badge variant="secondary">{activeGuide.category}</Badge>
                  <span className="inline-flex items-center gap-1 text-xs text-slate-500">
                    <Clock className="h-3.5 w-3.5" /> {activeGuide.readMinutes} min read
                  </span>
                </div>
                <h2 className="mt-2 text-xl font-bold tracking-tight text-slate-900 dark:text-slate-100">
                  {activeGuide.title}
                </h2>
                <p className="mt-1.5 text-sm text-slate-600 dark:text-slate-300">
                  {activeGuide.summary}
                </p>

                {/* Section jump links */}
                <div className="mt-4 flex flex-wrap gap-1.5">
                  {activeGuide.sections.map((sec) => (
                    <a
                      key={sec.id}
                      href={`#${sec.id}`}
                      className="rounded-md border border-slate-200 bg-slate-50 px-2.5 py-1 text-xs text-slate-600 transition-colors hover:border-emerald-400 hover:text-emerald-700 dark:border-slate-700 dark:bg-slate-800/70 dark:text-slate-300 dark:hover:text-emerald-300"
                    >
                      {sec.title}
                    </a>
                  ))}
                </div>
              </div>

              <div className="space-y-8">
                {activeGuide.sections.map((sec) => (
                  <section key={sec.id} id={sec.id} className="scroll-mt-6 space-y-3">
                    <h3 className="text-base font-semibold text-slate-900 dark:text-slate-100">
                      {sec.title}
                    </h3>

                    {sec.body && <SafeMarkdown content={sec.body} />}

                    {sec.callout && (
                      <CalloutBox
                        tone={sec.callout.tone}
                        title={sec.callout.title}
                        body={sec.callout.body}
                      />
                    )}

                    {sec.table && (
                      <div className="overflow-x-auto rounded-lg border border-slate-200 dark:border-slate-800">
                        <table className="w-full text-left text-xs">
                          <thead className="border-b border-slate-200 bg-slate-50 text-[11px] uppercase text-slate-500 dark:border-slate-800 dark:bg-slate-900/60">
                            <tr>
                              {sec.table.headers.map((h) => (
                                <th key={h} className="px-3.5 py-2.5 font-semibold">{h}</th>
                              ))}
                            </tr>
                          </thead>
                          <tbody className="divide-y divide-slate-100 dark:divide-slate-800/70">
                            {sec.table.rows.map((row, rIdx) => (
                              <tr key={rIdx}>
                                {row.map((cell, cIdx) => (
                                  <td
                                    key={cIdx}
                                    className={cn(
                                      'px-3.5 py-2.5 align-top',
                                      cIdx === 0 ? 'font-medium text-slate-900 dark:text-slate-100' : 'text-slate-600 dark:text-slate-300',
                                    )}
                                  >
                                    {cell}
                                  </td>
                                ))}
                              </tr>
                            ))}
                          </tbody>
                        </table>
                      </div>
                    )}

                    {sec.codeBlock && (
                      <CodePanel
                        label={sec.codeBlock.label}
                        language={sec.codeBlock.language}
                        code={sec.codeBlock.code}
                      />
                    )}

                    {sec.codeTabs && sec.codeTabs.length > 0 && (
                      <ProviderCodeTabs key={`${activeGuide.slug}-${sec.id}`} tabs={sec.codeTabs} />
                    )}

                    {sec.checklist && sec.checklist.length > 0 && (
                      <InteractiveChecklist guideSlug={activeGuide.slug} items={sec.checklist} />
                    )}
                  </section>
                ))}
              </div>
            </CardContent>
          </Card>
        </div>
      </div>
    </div>
  )
}
