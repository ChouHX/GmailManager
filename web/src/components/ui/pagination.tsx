import { cn } from '@/lib/utils'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'

/** Page-size choices offered by the tables. */
export const PAGE_SIZE_OPTIONS = [10, 20, 50, 100]

/** Minimal accessible pagination bar used by the account tables. */
interface PaginationProps {
  page: number
  pageCount: number
  onChange: (page: number) => void
  /** Current page size. When set together with onPageSizeChange a selector is shown. */
  pageSize?: number
  onPageSizeChange?: (size: number) => void
  /** Total row count, shown next to the page-size selector. */
  total?: number
  className?: string
}

function pageList(page: number, pageCount: number): (number | 'gap')[] {
  if (pageCount <= 7) return Array.from({ length: pageCount }, (_, i) => i + 1)
  const out: (number | 'gap')[] = [1]
  const start = Math.max(2, page - 1)
  const end = Math.min(pageCount - 1, page + 1)
  if (start > 2) out.push('gap')
  for (let i = start; i <= end; i++) out.push(i)
  if (end < pageCount - 1) out.push('gap')
  out.push(pageCount)
  return out
}

export function Pagination({
  page,
  pageCount,
  onChange,
  pageSize,
  onPageSizeChange,
  total,
  className,
}: PaginationProps) {
  const items = pageList(page, pageCount)
  const base =
    'inline-flex h-6 min-w-6 items-center justify-center rounded px-1.5 text-[11.5px] font-medium transition-colors disabled:pointer-events-none disabled:opacity-40'
  const showSize = Boolean(pageSize && onPageSizeChange)

  return (
    <nav className={cn('flex flex-wrap items-center gap-2', className)} aria-label="分页">
      {showSize && (
        <div className="flex items-center gap-1.5">
          <span className="whitespace-nowrap text-[10.5px] text-muted-foreground">每页</span>
          <Select
            value={String(pageSize)}
            onValueChange={(v) => onPageSizeChange?.(Number(v))}
          >
            <SelectTrigger size="sm" className="h-6 w-[70px] text-[11px]" aria-label="每页数量">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {PAGE_SIZE_OPTIONS.map((n) => (
                <SelectItem key={n} value={String(n)} className="text-[11px]">
                  {n}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          {typeof total === 'number' && (
            <span className="whitespace-nowrap text-[10.5px] text-muted-foreground">
              共 {total} 条
            </span>
          )}
        </div>
      )}

      <div className="flex items-center gap-1">
        <button
          type="button"
          className={cn(base, 'text-muted-foreground hover:bg-accent')}
          onClick={() => onChange(page - 1)}
          disabled={page <= 1}
          aria-label="上一页"
        >
          上一页
        </button>
        {items.map((it, i) =>
          it === 'gap' ? (
            <span key={`gap-${i}`} className={cn(base, 'text-muted-foreground')}>
              …
            </span>
          ) : (
            <button
              key={it}
              type="button"
              onClick={() => onChange(it)}
              aria-current={it === page ? 'page' : undefined}
              className={cn(
                base,
                it === page
                  ? 'bg-primary text-primary-foreground'
                  : 'text-muted-foreground hover:bg-accent',
              )}
            >
              {it}
            </button>
          ),
        )}
        <button
          type="button"
          className={cn(base, 'text-muted-foreground hover:bg-accent')}
          onClick={() => onChange(page + 1)}
          disabled={page >= pageCount}
          aria-label="下一页"
        >
          下一页
        </button>
      </div>
    </nav>
  )
}
