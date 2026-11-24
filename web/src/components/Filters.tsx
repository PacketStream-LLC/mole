import { SearchIcon } from "lucide-react";
import type { ReactNode } from "react";

import {
  InputGroup,
  InputGroupAddon,
  InputGroupInput,
} from "@/components/ui/input-group";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";

/**
 * Filters is the search-and-narrow strip the listing pages share.
 *
 * `action` is the page's primary control (e.g. "Add tunnel"). It rides this strip
 * rather than the page header so the create button sits with the tools that act on
 * the same list. The strip is one wrapping flex row:
 *   - phone: the search input shrinks to share its row with the action, and the
 *     segments drop to a full-width row beneath -- so nothing is crushed together.
 *   - sm and up: the action is pushed to the far end (search-left, action-right) and
 *     the segments sit inline between them, using the horizontal room.
 */
export function Filters({
  value,
  onChange,
  placeholder,
  label,
  children,
  action,
}: {
  value: string;
  onChange: (next: string) => void;
  placeholder: string;
  label: string;
  children?: ReactNode;
  action?: ReactNode;
}) {
  return (
    <div className="flex flex-wrap items-center gap-3">
      <InputGroup className="h-9 min-w-0 flex-1 sm:max-w-xs">
        <InputGroupAddon>
          <SearchIcon />
        </InputGroupAddon>
        <InputGroupInput
          value={value}
          onChange={(e) => onChange(e.target.value)}
          placeholder={placeholder}
          aria-label={label}
          spellCheck={false}
        />
      </InputGroup>

      {/* shrink-0 keeps the action at its label width while the input gives way on a
          phone; sm:order-last + sm:ml-auto move it past the segments to the far end. */}
      {action && <div className="shrink-0 sm:order-last sm:ml-auto">{action}</div>}

      {/* Full width on a phone so the chips get their own row instead of being wedged
          beside the action; inline from sm up. */}
      {children && <div className="w-full sm:w-auto">{children}</div>}
    </div>
  );
}

export interface SegmentOption<T extends string> {
  value: T;
  label: string;
  count: number;
}

/**
 * Segments narrows a listing to one subset, with the size of each shown up front.
 *
 * The count belongs on the control rather than only in the result: an operator
 * deciding whether to look at "unreachable" wants to know it is empty before
 * switching to it and finding out.
 */
export function Segments<T extends string>({
  value,
  onChange,
  options,
  label,
}: {
  value: T;
  onChange: (next: T) => void;
  options: SegmentOption<T>[];
  label: string;
}) {
  return (
    <ToggleGroup
      type="single"
      value={value}
      // Radix clears the value when the active item is pressed again; a listing always
      // has some filter applied, so an empty result is ignored rather than deselected.
      onValueChange={(next) => {
        if (next) onChange(next as T);
      }}
      variant="outline"
      size="sm"
      aria-label={label}
    >
      {options.map((option) => (
        <ToggleGroupItem key={option.value} value={option.value}>
          {option.label}
          <span className="text-muted-foreground ml-1.5 tabular-nums">{option.count}</span>
        </ToggleGroupItem>
      ))}
    </ToggleGroup>
  );
}
