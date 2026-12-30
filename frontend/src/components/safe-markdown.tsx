import type { ReactNode } from 'react'

/**
 * Lightweight, XSS-safe Markdown renderer built purely with React nodes
 * (never injects raw HTML). Supports headings, paragraphs,
 * bullet lists, fenced code blocks, inline code, bold, and safe http/https links.
 */
function renderInline(text: string): ReactNode[] {
  const nodes: ReactNode[] = []
  // Match [label](url), `code`, or **bold**
  const tokenRe = /(\[([^\]]+)\]\((https?:\/\/[^\s)]+)\)|`([^`]+)`|\*\*([^*]+)\*\*)/g
  let last = 0
  let match: RegExpExecArray | null
  let key = 0
  while ((match = tokenRe.exec(text)) !== null) {
    if (match.index > last) {
      nodes.push(text.slice(last, match.index))
    }
    if (match[2] && match[3]) {
      nodes.push(
        <a
          key={key++}
          href={match[3]}
          target="_blank"
          rel="noopener noreferrer"
          className="text-emerald-700 underline decoration-emerald-400 underline-offset-2 hover:text-emerald-800 dark:text-emerald-400"
        >
          {match[2]}
        </a>,
      )
    } else if (match[4]) {
      nodes.push(
        <code key={key++} className="rounded bg-slate-100 px-1 py-0.5 font-mono text-[11px] dark:bg-slate-800">
          {match[4]}
        </code>,
      )
    } else if (match[5]) {
      nodes.push(
        <strong key={key++} className="font-semibold text-slate-900 dark:text-slate-100">
          {match[5]}
        </strong>,
      )
    }
    last = match.index + match[0].length
  }
  if (last < text.length) {
    nodes.push(text.slice(last))
  }
  return nodes
}

export function SafeMarkdown({ content, className }: { content: string; className?: string }) {
  // Normalize common Snowsight rich-text HTML breaks (<br/>, <p>) into plain Markdown newlines safely.
  const raw = (content || '')
    .replace(/\r\n/g, '\n')
    .replace(/<br\s*\/?>/gi, '\n')
    .replace(/<\/p>/gi, '\n\n')
    .replace(/<p[^>]*>/gi, '')
    .replace(/<\/?(?:div|span|ul|ol)[^>]*>/gi, '\n')
    .replace(/<li[^>]*>/gi, '- ')
    .replace(/<\/li>/gi, '\n')
    .replace(/<[^>]+>/g, '')
    .replace(/\n{3,}/g, '\n\n')
    .trim()
  if (!raw) return null

  const lines = raw.split('\n')
  const blocks: ReactNode[] = []
  let i = 0
  let key = 0

  while (i < lines.length) {
    const line = lines[i]
    const trimmed = line.trim()
    if (!trimmed) {
      i++
      continue
    }
    // Fenced code block
    if (trimmed.startsWith('```')) {
      i++
      const codeLines: string[] = []
      while (i < lines.length && !lines[i].trim().startsWith('```')) {
        codeLines.push(lines[i])
        i++
      }
      if (i < lines.length) i++
      blocks.push(
        <pre
          key={key++}
          className="overflow-x-auto rounded-lg border border-slate-200 bg-slate-50 p-3 font-mono text-xs text-slate-700 dark:border-slate-800 dark:bg-slate-950 dark:text-slate-300"
        >
          {codeLines.join('\n')}
        </pre>,
      )
      continue
    }
    // Headings
    const hMatch = /^(#{1,3})\s+(.+)$/.exec(trimmed)
    if (hMatch) {
      const level = hMatch[1].length
      const cls =
        level === 1
          ? 'text-base font-bold text-slate-900 dark:text-slate-100'
          : level === 2
            ? 'text-sm font-semibold text-slate-900 dark:text-slate-100'
            : 'text-xs font-semibold uppercase tracking-wide text-slate-600 dark:text-slate-300'
      blocks.push(
        <div key={key++} className={cls}>
          {renderInline(hMatch[2])}
        </div>,
      )
      i++
      continue
    }
    // Bullet list
    if (/^[-*]\s+/.test(trimmed)) {
      const items: string[] = []
      while (i < lines.length && /^[-*]\s+/.test(lines[i].trim())) {
        items.push(lines[i].trim().replace(/^[-*]\s+/, ''))
        i++
      }
      blocks.push(
        <ul key={key++} className="list-disc space-y-1 pl-5 text-sm text-slate-700 dark:text-slate-300">
          {items.map((it, idx) => (
            <li key={idx}>{renderInline(it)}</li>
          ))}
        </ul>,
      )
      continue
    }
    // Paragraph
    const para: string[] = []
    while (
      i < lines.length &&
      lines[i].trim() &&
      !lines[i].trim().startsWith('```') &&
      !/^#{1,3}\s+/.test(lines[i].trim()) &&
      !/^[-*]\s+/.test(lines[i].trim())
    ) {
      para.push(lines[i].trim())
      i++
    }
    blocks.push(
      <p key={key++} className="text-sm leading-relaxed text-slate-700 dark:text-slate-300">
        {renderInline(para.join(' '))}
      </p>,
    )
  }

  return <div className={className ? `space-y-2.5 ${className}` : 'space-y-2.5'}>{blocks}</div>
}
