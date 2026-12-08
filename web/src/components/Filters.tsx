import { SearchIcon } from "lucide-react";
import type { ReactNode } from "react";

import {
  InputGroup,
  InputGroupAddon,
  InputGroupInput,
} from "@/components/ui/input-group";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";

/**
 * Filters is the search-and-narrow strip the listing pages share. `action` is the page's
 * primary control (e.g. "Add tunnel"), placed here so it sits with the tools for the
 * same list.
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

      {/* The action keeps its label width on a phone and moves to the far end from sm up. */}
      {action && <div className="shrink-0 sm:order-last sm:ml-auto">{action}</div>}

      {/* Full width on a phone so the segments get their own row. */}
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
 * Segments narrows a listing to one subset. Each subset shows its count, so an empty
 * one is visible before switching to it.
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
      // has a filter applied, so that is ignored.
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
