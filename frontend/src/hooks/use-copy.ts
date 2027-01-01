import { useCallback } from 'react'
import { useToast } from '@/hooks/use-toast'

export function useCopy() {
  const toast = useToast()
  return useCallback(
    (text: string, label = 'Copied') => {
      if (!navigator.clipboard) {
        toast.error('Clipboard unavailable')
        return
      }
      void navigator.clipboard
        .writeText(text)
        .then(() => toast.success(label.toLowerCase().includes('copied') ? label : `${label} copied`))
        .catch(() => toast.error('Copy failed'))
    },
    [toast],
  )
}
