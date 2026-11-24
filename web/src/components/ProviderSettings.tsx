import { useQueryClient } from "@tanstack/react-query";
import { CircleAlertIcon, Settings2Icon } from "lucide-react";
import { useEffect, useMemo, useState } from "react";

import { useAuth } from "@/auth/AuthContext";
import { Alert, AlertDescription } from "@/components/reui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Field, FieldDescription, FieldGroup, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetFooter,
  SheetHeader,
  SheetTitle,
  SheetTrigger,
} from "@/components/ui/sheet";

export function ProviderSettings() {
  const queryClient = useQueryClient();
  const { providerInputs, providerValues, setProviderValues } = useAuth();
  const [open, setOpen] = useState(false);
  const [draft, setDraft] = useState<Record<string, string>>(providerValues);

  useEffect(() => setDraft(providerValues), [providerValues]);

  const missingRequired = providerInputs.some(
    (input) => input.required && !draft[input.header]?.trim(),
  );
  const dirty = providerInputs.some(
    (input) => (draft[input.header]?.trim() ?? "") !== (providerValues[input.header] ?? ""),
  );
  const configuredCount = providerInputs.filter(
    (input) => providerValues[input.header]?.trim(),
  ).length;
  const summary = useMemo(() => {
    const input = providerInputs[0];
    if (providerInputs.length === 1 && input) {
      const value = providerValues[input.header]?.trim();
      return value ? `${input.label}: ${value}` : input.emptyLabel;
    }
    return configuredCount === providerInputs.length
      ? `${configuredCount} settings applied`
      : `Configure request settings`;
  }, [configuredCount, providerInputs, providerValues]);

  if (providerInputs.length === 0) return null;

  async function applyValues(values: Record<string, string>) {
    setProviderValues(values);
    await queryClient.invalidateQueries({
      predicate: (query) => query.queryKey[0] !== "auth-methods",
    });
    setOpen(false);
  }

  return (
    <Sheet open={open} onOpenChange={setOpen}>
      <SheetTrigger asChild>
        <Button
          variant="outline"
          size="sm"
          className="max-w-64 justify-start"
          aria-label="Open request settings"
        >
          <Settings2Icon />
          <span className="truncate">{summary}</span>
          {missingRequired && (
            <span className="bg-warn ml-1 size-1.5 shrink-0 rounded-full" aria-hidden />
          )}
        </Button>
      </SheetTrigger>
      <SheetContent className="data-[side=right]:w-[calc(100%_-_1rem)] data-[side=right]:max-w-md sm:data-[side=right]:w-full">
        <SheetHeader className="border-b px-6 py-5 pr-14">
          <div className="flex items-center gap-2">
            <SheetTitle>Request settings</SheetTitle>
            <Badge variant={missingRequired ? "outline" : "secondary"}>
              {configuredCount}/{providerInputs.length} set
            </Badge>
          </div>
          <SheetDescription>
            These values are provided by the tower and attached only to requests that need them.
          </SheetDescription>
        </SheetHeader>

        <form
          className="flex min-h-0 flex-1 flex-col"
          onSubmit={(event) => {
            event.preventDefault();
            if (!missingRequired) void applyValues(draft);
          }}
        >
          <div className="flex-1 overflow-y-auto px-6 py-6">
            {missingRequired && (
              <Alert variant="warning" className="mb-6">
                <CircleAlertIcon />
                <AlertDescription className="text-foreground">
                  Complete the required settings before loading scoped resources.
                </AlertDescription>
              </Alert>
            )}

            <FieldGroup>
              {providerInputs.map((input) => (
                <Field key={input.header}>
                  <FieldLabel htmlFor={`provider-setting-${input.header}`}>
                    {input.label}
                    {input.required && <Badge variant="outline">Required</Badge>}
                  </FieldLabel>
                  <Input
                    id={`provider-setting-${input.header}`}
                    value={draft[input.header] ?? ""}
                    placeholder={input.placeholder}
                    spellCheck={false}
                    autoComplete="off"
                    onChange={(event) =>
                      setDraft((current) => ({
                        ...current,
                        [input.header]: event.target.value,
                      }))
                    }
                  />
                  {input.description && <FieldDescription>{input.description}</FieldDescription>}
                </Field>
              ))}
            </FieldGroup>
          </div>

          <SheetFooter className="border-t px-6 py-4 sm:flex-row sm:justify-between">
            <Button
              type="button"
              variant="ghost"
              disabled={configuredCount === 0}
              onClick={() => void applyValues({})}
            >
              Clear settings
            </Button>
            <div className="flex gap-2">
              <Button type="button" variant="outline" onClick={() => setOpen(false)}>
                Cancel
              </Button>
              <Button type="submit" disabled={!dirty || missingRequired}>
                Apply settings
              </Button>
            </div>
          </SheetFooter>
        </form>
      </SheetContent>
    </Sheet>
  );
}
