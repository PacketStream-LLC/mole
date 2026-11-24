import { TriangleAlertIcon } from "lucide-react";
import type { ReactNode } from "react";

import { Alert, AlertDescription, AlertTitle } from "@/components/reui/alert";
import {
  Empty,
  EmptyDescription,
  EmptyHeader,
  EmptyTitle,
  EmptyContent,
} from "@/components/ui/empty";
import { Skeleton } from "@/components/ui/skeleton";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { cn } from "@/lib/utils";

export interface Column<T> {
  key: string;
  header: string;
  render: (row: T) => ReactNode;
  /**
   * Drop this column on a phone. Reserve it for context (ids, timestamps, owners):
   * a column carrying identity or state must survive every viewport, because the
   * narrow view is the one an operator reads mid-incident.
   */
  optional?: boolean;
  /** Drop even earlier, at the smallest widths. */
  secondary?: boolean;
  /** Right-align, for action clusters. */
  align?: "end";
  nowrap?: boolean;
}

interface DataTableProps<T> {
  columns: Column<T>[];
  rows: T[];
  rowKey: (row: T) => string;
  isLoading?: boolean;
  error?: Error | null;
  /** Shown when the resource genuinely has no rows. */
  empty: ReactNode;
  /** Shown when a filter excluded everything, which is not the same as having none. */
  noMatches?: ReactNode;
  filtered?: boolean;
}

function colClass<T>(col: Column<T>): string {
  return cn(
    col.optional && "hidden md:table-cell",
    col.secondary && "hidden lg:table-cell",
    (col.nowrap || col.align === "end") && "whitespace-nowrap",
    col.align === "end" && "text-right",
  );
}

/**
 * DataTable renders a listing with distinct loading, error, empty and no-matches
 * states. Those last two are separated deliberately: collapsing them makes a filter
 * with no hits look identical to an account with nothing in it, and makes a failed
 * request look like an empty deployment.
 *
 * Loading renders skeleton rows in the real column layout rather than a spinner, so
 * the page does not reflow when data arrives.
 */
export function DataTable<T>({
  columns,
  rows,
  rowKey,
  isLoading,
  error,
  empty,
  noMatches,
  filtered = false,
}: DataTableProps<T>) {
  if (error) {
    return (
      <Alert variant="destructive">
        <TriangleAlertIcon />
        <AlertTitle>That request failed</AlertTitle>
        <AlertDescription>{error.message}</AlertDescription>
      </Alert>
    );
  }

  const showEmpty = !isLoading && rows.length === 0;

  return (
    <div className="bg-card overflow-hidden rounded-xl border">
      <Table>
        {/* Header sits on a muted band, matching reUI's data-grid: it separates the
            column labels from the rows without needing a heavier rule. */}
        <TableHeader className="bg-muted/50">
          <TableRow className="hover:bg-transparent">
            {columns.map((col) => (
              <TableHead
                key={col.key}
                className={cn("h-11 px-4 text-muted-foreground", colClass(col))}
              >
                {col.header || <span className="sr-only">Actions</span>}
              </TableHead>
            ))}
          </TableRow>
        </TableHeader>
        <TableBody>
          {isLoading &&
            Array.from({ length: 3 }, (_, i) => (
              <TableRow key={`skeleton-${i}`} aria-hidden className="hover:bg-transparent">
                {columns.map((col) => (
                  <TableCell key={col.key} className={cn("px-4 py-3", colClass(col))}>
                    <Skeleton
                      className="h-4"
                      style={{ width: `${45 + ((i * 17) % 40)}%` }}
                    />
                  </TableCell>
                ))}
              </TableRow>
            ))}

          {!isLoading &&
            rows.map((row) => (
              <TableRow key={rowKey(row)} className="hover:bg-muted/40">
                {columns.map((col) => (
                  <TableCell
                    key={col.key}
                    className={cn("px-4 py-3 align-top", colClass(col))}
                  >
                    {col.render(row)}
                  </TableCell>
                ))}
              </TableRow>
            ))}
        </TableBody>
      </Table>

      {isLoading && <span className="sr-only">Loading…</span>}

      {showEmpty && (
        <div className="border-t">{filtered ? (noMatches ?? <NoMatches />) : empty}</div>
      )}
    </div>
  );
}

function NoMatches() {
  return (
    <Empty className="border-0">
      <EmptyHeader>
        <EmptyTitle>No matches</EmptyTitle>
        <EmptyDescription>Nothing here matches that filter.</EmptyDescription>
      </EmptyHeader>
    </Empty>
  );
}

/** EmptyState is the shared shape for a genuinely empty resource. */
export function EmptyState({
  title,
  body,
  hint,
  action,
}: {
  title: string;
  body: ReactNode;
  hint?: string;
  /** action is the way out of the empty state, when the operator has one here. */
  action?: ReactNode;
}) {
  return (
    <Empty className="border-0">
      <EmptyHeader>
        <EmptyTitle>{title}</EmptyTitle>
        <EmptyDescription>{body}</EmptyDescription>
      </EmptyHeader>
      {(action || hint) && (
        <EmptyContent>
          {action}
          {hint && (
            <code className="bg-muted text-muted-foreground rounded-md px-2 py-1 font-mono text-xs">
              {hint}
            </code>
          )}
        </EmptyContent>
      )}
    </Empty>
  );
}
