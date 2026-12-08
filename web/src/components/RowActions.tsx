import { MoreVerticalIcon } from "lucide-react";
import type { ReactNode } from "react";

import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";

/**
 * RowActions keeps a row's destructive action in reach and folds the rest behind a menu
 * at narrow widths, where stacked buttons would dominate the page.
 */
export function RowActions({
  primary,
  secondary,
}: {
  primary: ReactNode;
  secondary: { label: string; onSelect: () => void; disabled?: boolean; icon?: ReactNode }[];
}) {
  const available = secondary.filter((s) => !s.disabled);

  return (
    <div className="flex items-center justify-end gap-2">
      {available.length > 0 && (
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <Button variant="ghost" size="icon" className="size-8">
              <MoreVerticalIcon />
              <span className="sr-only">More actions</span>
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end">
            {available.map((s) => (
              <DropdownMenuItem key={s.label} onSelect={s.onSelect}>
                {s.icon}
                {s.label}
              </DropdownMenuItem>
            ))}
          </DropdownMenuContent>
        </DropdownMenu>
      )}
      {primary}
    </div>
  );
}
