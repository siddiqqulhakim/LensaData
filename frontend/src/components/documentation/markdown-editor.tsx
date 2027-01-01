import { useRef, useState } from 'react'
import {
  Bold,
  Code,
  Columns2,
  Eye,
  FileCode2,
  Heading2,
  Heading3,
  Italic,
  Link2,
  List,
  ListOrdered,
  Pencil,
  Quote,
  Table2,
} from 'lucide-react'
import { SafeMarkdown } from '@/components/safe-markdown'
import { cn } from '@/lib/utils'

type ViewMode = 'edit' | 'split' | 'preview'

interface MarkdownEditorProps {
  value: string
  onChange: (next: string) => void
  placeholder?: string
  minHeightClass?: string
}

export function MarkdownEditor({
  value,
  onChange,
  placeholder = 'Write documentation in Markdown…',
  minHeightClass = 'min-h-[320px]',
}: MarkdownEditorProps) {
  const [mode, setMode] = useState<ViewMode>('split')
  const textareaRef = useRef<HTMLTextAreaElement | null>(null)

  const applyWrap = (prefix: string, suffix = '', fallback = 'text') => {
    const el = textareaRef.current
    if (!el) {
      onChange(`${value}${prefix}${fallback}${suffix}`)
      return
    }
    const start = el.selectionStart
    const end = el.selectionEnd
    const selected = value.slice(start, end) || fallback
    const next = value.slice(0, start) + prefix + selected + suffix + value.slice(end)
    onChange(next)
    window.requestAnimationFrame(() => {
      el.focus()
      el.setSelectionRange(start + prefix.length, start + prefix.length + selected.length)
    })
  }

  const insertBlock = (snippet: string) => {
    const el = textareaRef.current
    if (!el) {
      onChange(value ? `${value}\n\n${snippet}` : snippet)
      return
    }
    const start = el.selectionStart
    const end = el.selectionEnd
    const before = value.slice(0, start)
    const after = value.slice(end)
    const sep = before.length > 0 && !before.endsWith('\n') ? '\n\n' : ''
    const next = before + sep + snippet + after
    onChange(next)
    window.requestAnimationFrame(() => {
      el.focus()
      const pos = before.length + sep.length + snippet.length
      el.setSelectionRange(pos, pos)
    })
  }

  const tools = [
    { icon: Heading2, label: 'Heading 2', run: () => insertBlock('## Section Heading') },
    { icon: Heading3, label: 'Heading 3', run: () => insertBlock('### Subsection') },
    { icon: Bold, label: 'Bold', run: () => applyWrap('**', '**', 'bold text') },
    { icon: Italic, label: 'Italic', run: () => applyWrap('*', '*', 'italic text') },
    { icon: Code, label: 'Inline Code', run: () => applyWrap('`', '`', 'code') },
    { icon: FileCode2, label: 'Code Block', run: () => insertBlock('```sql\nSELECT * FROM table_name LIMIT 10;\n```') },
    { icon: List, label: 'Bullet List', run: () => insertBlock('- Item 1\n- Item 2') },
    { icon: ListOrdered, label: 'Numbered List', run: () => insertBlock('1. First step\n2. Second step') },
    { icon: Quote, label: 'Quote', run: () => insertBlock('> Important note or business rule.') },
    { icon: Table2, label: 'Table', run: () => insertBlock('| Column | Description |\n| --- | --- |\n| id | Primary key |') },
    { icon: Link2, label: 'Link', run: () => applyWrap('[', '](https://example.com)', 'link label') },
  ]

  return (
    <div className="overflow-hidden rounded-lg border border-slate-200 bg-white dark:border-slate-700 dark:bg-slate-900">
      {/* Toolbar */}
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-slate-200 bg-slate-50 px-2.5 py-1.5 dark:border-slate-800 dark:bg-slate-900/80">
        <div className="flex flex-wrap items-center gap-0.5">
          {tools.map((t) => (
            <button
              key={t.label}
              type="button"
              title={t.label}
              aria-label={t.label}
              disabled={mode === 'preview'}
              onClick={t.run}
              className="rounded p-1.5 text-slate-600 transition-colors hover:bg-slate-200/70 hover:text-slate-900 disabled:opacity-40 dark:text-slate-400 dark:hover:bg-slate-800 dark:hover:text-slate-100"
            >
              <t.icon className="h-3.5 w-3.5" />
            </button>
          ))}
        </div>

        <div className="inline-flex rounded-md border border-slate-200 bg-white p-0.5 text-[11px] dark:border-slate-700 dark:bg-slate-950">
          {(
            [
              { id: 'edit', label: 'Edit', icon: Pencil },
              { id: 'split', label: 'Split', icon: Columns2 },
              { id: 'preview', label: 'Preview', icon: Eye },
            ] as const
          ).map((m) => (
            <button
              key={m.id}
              type="button"
              onClick={() => setMode(m.id)}
              className={cn(
                'inline-flex items-center gap-1 rounded px-2 py-1 font-medium transition-colors',
                mode === m.id
                  ? 'bg-emerald-50 text-emerald-800 dark:bg-emerald-950/60 dark:text-emerald-300'
                  : 'text-slate-500 hover:text-slate-800 dark:text-slate-400 dark:hover:text-slate-200',
              )}
            >
              <m.icon className="h-3 w-3" /> {m.label}
            </button>
          ))}
        </div>
      </div>

      {/* Editor + Live Preview */}
      <div className={cn('grid', mode === 'split' ? 'grid-cols-1 divide-y md:grid-cols-2 md:divide-x md:divide-y-0 dark:divide-slate-800' : 'grid-cols-1')}>
        {mode !== 'preview' && (
          <textarea
            ref={textareaRef}
            value={value}
            onChange={(e) => onChange(e.target.value)}
            placeholder={placeholder}
            className={cn(
              'w-full resize-y bg-white p-3.5 font-mono text-xs leading-relaxed text-slate-800 placeholder:text-slate-400 focus:outline-none dark:bg-slate-950 dark:text-slate-100',
              minHeightClass,
            )}
          />
        )}
        {mode !== 'edit' && (
          <div className={cn('overflow-y-auto bg-slate-50/40 p-4 dark:bg-slate-900/30', minHeightClass)}>
            {value.trim() ? (
              <SafeMarkdown content={value} />
            ) : (
              <p className="text-xs italic text-slate-400">Live preview will appear here…</p>
            )}
          </div>
        )}
      </div>
    </div>
  )
}
