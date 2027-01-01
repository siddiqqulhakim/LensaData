import { Download, ExternalLink, FileText } from 'lucide-react'
import { Button } from '@/components/ui'
import { formatFileSize } from './types'

interface PdfViewerProps {
  title: string
  fileUrl: string
  fileName?: string | null
  fileSizeBytes?: number | null
}

export function PdfViewer({ title, fileUrl, fileName, fileSizeBytes }: PdfViewerProps) {
  const downloadUrl = `${fileUrl}${fileUrl.includes('?') ? '&' : '?'}download=1`

  return (
    <div className="overflow-hidden rounded-lg border border-slate-200 bg-white dark:border-slate-800 dark:bg-slate-900">
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-slate-200 bg-slate-50 px-3.5 py-2 dark:border-slate-800 dark:bg-slate-900/70">
        <div className="flex min-w-0 items-center gap-2 text-xs">
          <FileText className="h-4 w-4 shrink-0 text-rose-600" />
          <span className="truncate font-medium text-slate-800 dark:text-slate-200">
            {fileName || `${title}.pdf`}
          </span>
          {fileSizeBytes ? (
            <span className="shrink-0 text-[11px] text-slate-400">
              ({formatFileSize(fileSizeBytes)})
            </span>
          ) : null}
        </div>
        <div className="flex items-center gap-1.5">
          <a href={fileUrl} target="_blank" rel="noopener noreferrer">
            <Button size="sm" variant="outline">
              <ExternalLink className="h-3.5 w-3.5" /> Open Tab
            </Button>
          </a>
          <a href={downloadUrl}>
            <Button size="sm" variant="outline">
              <Download className="h-3.5 w-3.5" /> Download
            </Button>
          </a>
        </div>
      </div>

      <iframe
        src={fileUrl}
        title={title}
        className="h-[680px] w-full border-0 bg-slate-100 dark:bg-slate-950"
      />
    </div>
  )
}
