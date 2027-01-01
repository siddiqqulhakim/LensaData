import { useId } from 'react'

export function BrandLogo({ className = 'h-7 w-7' }: { className?: string }) {
  const uid = useId().replace(/:/g, '')
  const bgId = `ld-bg-${uid}`
  const emId = `ld-em-${uid}`

  return (
    <svg
      xmlns="http://www.w3.org/2000/svg"
      viewBox="0 0 64 64"
      fill="none"
      className={className}
      aria-hidden="true"
    >
      <defs>
        <linearGradient id={bgId} x1="8" y1="4" x2="56" y2="60" gradientUnits="userSpaceOnUse">
          <stop offset="0%" stopColor="#253144" />
          <stop offset="100%" stopColor="#0F172A" />
        </linearGradient>
        <linearGradient id={emId} x1="12" y1="12" x2="52" y2="52" gradientUnits="userSpaceOnUse">
          <stop offset="0%" stopColor="#34D399" />
          <stop offset="55%" stopColor="#10B981" />
          <stop offset="100%" stopColor="#14B8A6" />
        </linearGradient>
      </defs>
      <rect
        x="2"
        y="2"
        width="60"
        height="60"
        rx="15"
        fill={`url(#${bgId})`}
        stroke="#475569"
        strokeOpacity="0.55"
        strokeWidth="1.25"
      />
      <g stroke={`url(#${emId})`} strokeWidth="5.2" strokeLinecap="butt">
        <path d="M 14.8 19.95 A 21 21 0 0 1 49.2 19.95" />
        <path d="M 51.03 23.13 A 21 21 0 0 1 33.83 52.92" />
        <path d="M 30.17 52.92 A 21 21 0 0 1 12.97 23.13" />
      </g>
      <polygon
        points="32,22.3 22.3,39.1 41.7,39.1"
        stroke={`url(#${emId})`}
        strokeWidth="3.2"
        strokeLinejoin="round"
        fill="none"
      />
      <circle cx="32" cy="22.3" r="4.6" fill={`url(#${emId})`} />
      <circle cx="22.3" cy="39.1" r="4.6" fill={`url(#${emId})`} />
      <circle cx="41.7" cy="39.1" r="4.6" fill={`url(#${emId})`} />
    </svg>
  )
}
