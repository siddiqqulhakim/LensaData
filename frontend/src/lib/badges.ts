// Badge colour palette ported from mata-platform (src/modules/catalog/views/assetTypes.js),
// extended with domain colours and dark-mode variants.
// Pastel pattern: bg-*-50 text-*-700 border-*-200 (+ dark:bg-*-950/40 dark:text-*-300 dark:border-*-800).
// Status semantics (Fase 3.7): pass/approved/success/completed = emerald soft;
// fail/error/failed/rejected = rose soft; warn/pending/running = amber soft;
// cancelled/draft/queued/skipped = slate soft.

const GRAY = 'bg-slate-50 text-slate-700 border-slate-200 dark:bg-slate-800 dark:text-slate-300 dark:border-slate-700'
const EMERALD = 'bg-emerald-50 text-emerald-700 border-emerald-200 dark:bg-emerald-950/40 dark:text-emerald-300 dark:border-emerald-800'
const ROSE = 'bg-rose-50 text-rose-700 border-rose-200 dark:bg-rose-950/40 dark:text-rose-300 dark:border-rose-800'
const AMBER = 'bg-amber-50 text-amber-700 border-amber-200 dark:bg-amber-950/40 dark:text-amber-300 dark:border-amber-800'

/** Badge class for a catalog asset type (model/source/seed/snapshot/table/view). */
export function typeBadgeClass(type?: string | null): string {
  switch ((type ?? '').toLowerCase()) {
    case 'model':
      return 'bg-blue-50 text-blue-700 border-blue-200 dark:bg-blue-950/40 dark:text-blue-300 dark:border-blue-800'
    case 'source':
      return 'bg-purple-50 text-purple-700 border-purple-200 dark:bg-purple-950/40 dark:text-purple-300 dark:border-purple-800'
    case 'seed':
      return 'bg-green-50 text-green-700 border-green-200 dark:bg-green-950/40 dark:text-green-300 dark:border-green-800'
    case 'snapshot':
      return 'bg-violet-50 text-violet-700 border-violet-200 dark:bg-violet-950/40 dark:text-violet-300 dark:border-violet-800'
    case 'table':
      return 'bg-amber-50 text-amber-700 border-amber-200 dark:bg-amber-950/40 dark:text-amber-300 dark:border-amber-800'
    case 'view':
      return 'bg-teal-50 text-teal-700 border-teal-200 dark:bg-teal-950/40 dark:text-teal-300 dark:border-teal-800'
    case 'semantic_view':
      return 'bg-cyan-50 text-cyan-700 border-cyan-200 dark:bg-cyan-950/40 dark:text-cyan-300 dark:border-cyan-800'
    default:
      return GRAY
  }
}

/** Policy kind badge (Milestone 0 — Masking, Row Access, Aggregation, Projection, Privacy). */
export function policyKindBadgeClass(kind?: string | null): string {
  switch ((kind ?? '').toUpperCase()) {
    case 'MASKING_POLICY':
      return AMBER
    case 'ROW_ACCESS_POLICY':
      return ROSE
    case 'AGGREGATION_POLICY':
      return 'bg-purple-50 text-purple-700 border-purple-200 dark:bg-purple-950/40 dark:text-purple-300 dark:border-purple-800'
    case 'PROJECTION_POLICY':
      return 'bg-sky-50 text-sky-700 border-sky-200 dark:bg-sky-950/40 dark:text-sky-300 dark:border-sky-800'
    case 'PRIVACY_POLICY':
      return 'bg-violet-50 text-violet-700 border-violet-200 dark:bg-violet-950/40 dark:text-violet-300 dark:border-violet-800'
    default:
      return GRAY
  }
}

export const secureBadgeClass =
  'bg-amber-50 text-amber-800 border-amber-200 dark:bg-amber-950/40 dark:text-amber-300 dark:border-amber-800'

export const maskedBadgeClass =
  'bg-amber-50 text-amber-700 border-amber-200 dark:bg-amber-950/40 dark:text-amber-300 dark:border-amber-800'

/** Badge class for a dbt run status. */
export function runStatusBadgeClass(status?: string | null): string {
  switch ((status ?? '').toLowerCase()) {
    case 'success':
    case 'pass':
      return EMERALD
    case 'error':
    case 'fail':
      return ROSE
    case 'warn':
      return AMBER
    case 'skipped':
      return GRAY
    default:
      return GRAY
  }
}

/** Generic status badge for ingestion runs / approvals / glossary. */
export function statusBadgeClass(status?: string | null): string {
  switch ((status ?? '').toLowerCase()) {
    case 'success':
    case 'pass':
    case 'approved':
    case 'completed':
    case 'active':
      return EMERALD
    case 'error':
    case 'fail':
    case 'failed':
    case 'rejected':
      return ROSE
    case 'warn':
    case 'pending':
    case 'pending_approval':
    case 'pending_steward':
    case 'pending_owner':
    case 'running':
      return AMBER
    default:
      return GRAY
  }
}

/** Badge class for a sensitivity score 1..4 (mata-platform palette). */
export function sensitivityBadgeClass(score: number | string | null | undefined): string {
  switch (Number(score)) {
    case 1:
      return EMERALD
    case 2:
      return AMBER
    case 3:
      return 'bg-orange-50 text-orange-700 border-orange-200 dark:bg-orange-950/40 dark:text-orange-300 dark:border-orange-800'
    case 4:
      return ROSE
    default:
      return GRAY
  }
}

/** Badge class for a LensaData domain slug. */
export function domainBadgeClass(slug?: string | null): string {
  switch ((slug ?? '').toLowerCase()) {
    case 'mining':
      return 'bg-amber-50 text-amber-700 border-amber-200 dark:bg-amber-950/40 dark:text-amber-300 dark:border-amber-800'
    case 'processing':
      return 'bg-teal-50 text-teal-700 border-teal-200 dark:bg-teal-950/40 dark:text-teal-300 dark:border-teal-800'
    case 'ops':
      return 'bg-violet-50 text-violet-700 border-violet-200 dark:bg-violet-950/40 dark:text-violet-300 dark:border-violet-800'
    default:
      return GRAY
  }
}

/** Classification badge (blue) and PII / sensitive tag (red). */
export const classificationBadgeClass =
  'bg-blue-50 text-blue-700 border-blue-200 dark:bg-blue-950/40 dark:text-blue-300 dark:border-blue-800'
export const piiBadgeClass = ROSE

/** Key / glossary-term chips use the lime accent from mata-platform. */
export const keyBadgeClass =
  'bg-[#A7D129]/20 text-[#1A1A1A] border-[#A7D129] dark:bg-[#A7D129]/25 dark:text-lime-100 dark:border-[#A7D129]'

/** Source origin badge: dbt is blue-ish, anything else gray. */
export function sourceOriginBadgeClass(origin?: string | null): string {
  return (origin ?? '').toLowerCase() === 'dbt'
    ? 'bg-sky-50 text-sky-700 border-sky-200 dark:bg-sky-950/40 dark:text-sky-300 dark:border-sky-800'
    : GRAY
}

/** Certification status: none=gray, verified=emerald, deprecated=amber. */
export function certificationBadgeClass(status?: string | null): string {
  switch ((status ?? '').toLowerCase()) {
    case 'verified':
      return EMERALD
    case 'deprecated':
      return AMBER
    default:
      return GRAY
  }
}

/** Data tier: tier_1=rose, tier_2=orange, tier_3=blue. */
export function tierBadgeClass(tier?: string | null): string {
  switch ((tier ?? '').toLowerCase()) {
    case 'tier_1':
      return ROSE
    case 'tier_2':
      return 'bg-orange-50 text-orange-700 border-orange-200 dark:bg-orange-950/40 dark:text-orange-300 dark:border-orange-800'
    case 'tier_3':
      return 'bg-blue-50 text-blue-700 border-blue-200 dark:bg-blue-950/40 dark:text-blue-300 dark:border-blue-800'
    default:
      return GRAY
  }
}

/** Classification code → colour (severity order: public..pii). */
export function classificationBadgeClassByCode(code?: string | null): string {
  switch ((code ?? '').toLowerCase()) {
    case 'public':
      return EMERALD
    case 'internal':
      return 'bg-blue-50 text-blue-700 border-blue-200 dark:bg-blue-950/40 dark:text-blue-300 dark:border-blue-800'
    case 'confidential':
      return AMBER
    case 'restricted':
      return 'bg-orange-50 text-orange-700 border-orange-200 dark:bg-orange-950/40 dark:text-orange-300 dark:border-orange-800'
    case 'pii':
      return ROSE
    default:
      return GRAY
  }
}

/** Glossary term status. */
export function glossaryStatusBadgeClass(status?: string | null): string {
  switch ((status ?? '').toLowerCase()) {
    case 'approved':
      return EMERALD
    case 'pending_approval':
      return AMBER
    case 'draft':
    case 'archived':
      return GRAY
    case 'deprecated':
      return 'bg-orange-50 text-orange-700 border-orange-200 dark:bg-orange-950/40 dark:text-orange-300 dark:border-orange-800'
    default:
      return GRAY
  }
}

/** Approval request status. */
export function approvalStatusBadgeClass(status?: string | null): string {
  switch ((status ?? '').toLowerCase()) {
    case 'pending_steward':
    case 'pending_owner':
      return AMBER
    case 'approved':
      return EMERALD
    case 'rejected':
      return ROSE
    case 'cancelled':
      return GRAY
    default:
      return GRAY
  }
}

/** Approval step status. */
export function stepStatusBadgeClass(status?: string | null): string {
  switch ((status ?? '').toLowerCase()) {
    case 'approved':
      return EMERALD
    case 'rejected':
      return ROSE
    case 'skipped':
      return GRAY
    default:
      return AMBER
  }
}

/** Quality assertion status. */
export function qualityStatusBadgeClass(status?: string | null): string {
  switch ((status ?? '').toLowerCase()) {
    case 'pass':
      return EMERALD
    case 'fail':
      return ROSE
    case 'warn':
      return AMBER
    default:
      return GRAY
  }
}

/** Human-friendly approval request type labels. */
export function requestTypeLabel(type?: string | null): string {
  switch ((type ?? '').toLowerCase()) {
    case 'asset_metadata_edit':
    case 'asset_edit':
      return 'Metadata Edit'
    case 'glossary_create':
      return 'Glossary Create'
    case 'glossary_update':
      return 'Glossary Update'
    case 'glossary_deprecate':
      return 'Glossary Archive'
    case 'asset_certification':
      return 'Asset Certification'
    case 'asset_ownership':
      return 'Asset Ownership'
    case 'classification_change':
      return 'Classification Change'
    default:
      return (type ?? '')
        .split('_')
        .filter(Boolean)
        .map((w) => w.charAt(0).toUpperCase() + w.slice(1))
        .join(' ') || 'Request'
  }
}

/** Lineage edge source label + palette classes. */
export function edgeSourceLabel(source?: string | null): string {
  switch ((source ?? '').toLowerCase()) {
    case 'dbt':
      return 'dbt'
    case 'snowflake_ddl':
      return 'Snowflake DDL'
    case 'snowflake_dependency':
      return 'Snowflake Dep'
    case 'snowflake_get_lineage':
      return 'Snowflake GET_LINEAGE'
    case 'snowflake_access_history':
      return 'Snowflake ACCESS_HISTORY'
    case 'snowflake_semantic_view':
      return 'Semantic View'
    case 'query_history':
      return 'Query History'
    default:
      return source || ''
  }
}

export function edgeSourceBadgeClass(source?: string | null): string {
  switch ((source ?? '').toLowerCase()) {
    case 'dbt':
      return 'bg-sky-50 text-sky-700 border-sky-200 dark:bg-sky-950/40 dark:text-sky-300 dark:border-sky-800'
    case 'snowflake_ddl':
      return 'bg-cyan-50 text-cyan-700 border-cyan-200 dark:bg-cyan-950/40 dark:text-cyan-300 dark:border-cyan-800'
    case 'snowflake_semantic_view':
      return 'bg-teal-50 text-teal-700 border-teal-200 dark:bg-teal-950/40 dark:text-teal-300 dark:border-teal-800'
    case 'snowflake_dependency':
      return 'bg-indigo-50 text-indigo-700 border-indigo-200 dark:bg-indigo-950/40 dark:text-indigo-300 dark:border-indigo-800'
    case 'snowflake_get_lineage':
      return 'bg-fuchsia-50 text-fuchsia-700 border-fuchsia-200 dark:bg-fuchsia-950/40 dark:text-fuchsia-300 dark:border-fuchsia-800'
    case 'snowflake_access_history':
      return 'bg-emerald-50 text-emerald-700 border-emerald-200 dark:bg-emerald-950/40 dark:text-emerald-300 dark:border-emerald-800'
    case 'query_history':
      return 'bg-amber-50 text-amber-700 border-amber-200 dark:bg-amber-950/40 dark:text-amber-300 dark:border-amber-800'
    default:
      return 'bg-slate-50 text-slate-700 border-slate-200 dark:bg-slate-800 dark:text-slate-300 dark:border-slate-700'
  }
}

/** Unified tag colour palette (color_key → pill classes). */
const TAG_COLORS: Record<string, { pill: string; dot: string }> = {
  green: { pill: 'bg-emerald-50 text-emerald-700 border-emerald-200 dark:bg-emerald-950/40 dark:text-emerald-300 dark:border-emerald-800', dot: 'bg-emerald-500' },
  blue: { pill: 'bg-blue-50 text-blue-700 border-blue-200 dark:bg-blue-950/40 dark:text-blue-300 dark:border-blue-800', dot: 'bg-blue-500' },
  amber: { pill: 'bg-amber-50 text-amber-700 border-amber-200 dark:bg-amber-950/40 dark:text-amber-300 dark:border-amber-800', dot: 'bg-amber-500' },
  orange: { pill: 'bg-orange-50 text-orange-700 border-orange-200 dark:bg-orange-950/40 dark:text-orange-300 dark:border-orange-800', dot: 'bg-orange-500' },
  red: { pill: 'bg-rose-50 text-rose-700 border-rose-200 dark:bg-rose-950/40 dark:text-rose-300 dark:border-rose-800', dot: 'bg-rose-500' },
  purple: { pill: 'bg-purple-50 text-purple-700 border-purple-200 dark:bg-purple-950/40 dark:text-purple-300 dark:border-purple-800', dot: 'bg-purple-500' },
  violet: { pill: 'bg-violet-50 text-violet-700 border-violet-200 dark:bg-violet-950/40 dark:text-violet-300 dark:border-violet-800', dot: 'bg-violet-500' },
  sky: { pill: 'bg-sky-50 text-sky-700 border-sky-200 dark:bg-sky-950/40 dark:text-sky-300 dark:border-sky-800', dot: 'bg-sky-500' },
  teal: { pill: 'bg-teal-50 text-teal-700 border-teal-200 dark:bg-teal-950/40 dark:text-teal-300 dark:border-teal-800', dot: 'bg-teal-500' },
  rose: { pill: 'bg-rose-50 text-rose-700 border-rose-200 dark:bg-rose-950/40 dark:text-rose-300 dark:border-rose-800', dot: 'bg-rose-500' },
  slate: { pill: 'bg-slate-50 text-slate-700 border-slate-200 dark:bg-slate-800 dark:text-slate-300 dark:border-slate-700', dot: 'bg-slate-500' },
}

export function tagColorBadgeClass(colorKey?: string | null): string {
  return (TAG_COLORS[(colorKey ?? 'slate').toLowerCase()] ?? TAG_COLORS.slate).pill
}

export function tagColorDotClass(colorKey?: string | null): string {
  return (TAG_COLORS[(colorKey ?? 'slate').toLowerCase()] ?? TAG_COLORS.slate).dot
}

export const TAG_COLOR_KEYS = ['slate', 'green', 'blue', 'amber', 'orange', 'red', 'purple', 'violet', 'sky', 'teal', 'rose']
