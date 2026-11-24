import { TriangleAlertIcon } from "lucide-react";
import { useState } from "react";

import type { ClientInfo } from "@/api/types";
import { Alert, AlertDescription, AlertTitle } from "@/components/reui/alert";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Field, FieldDescription, FieldGroup, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";

/**
 * RenameClientDialog names a client for the console.
 *
 * A client reports its own name -- its --name, or its host name -- every time it
 * connects. A rename here holds over that, and clearing it returns to the reported one,
 * so the field says what the client reports instead of leaving that to be guessed.
 */
export function RenameClientDialog({
  client,
  open,
  busy,
  error,
  onSubmit,
  onClose,
}: {
  client: ClientInfo;
  open: boolean;
  busy: boolean;
  error?: string;
  onSubmit: (name: string) => void;
  onClose: () => void;
}) {
  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next) onClose();
      }}
    >
      <DialogContent className="sm:max-w-md">
        {/* Remounting per open drops a half-typed name from the last time. */}
        {open && (
          <RenameFields client={client} busy={busy} error={error} onSubmit={onSubmit} />
        )}
      </DialogContent>
    </Dialog>
  );
}

function RenameFields({
  client,
  busy,
  error,
  onSubmit,
}: {
  client: ClientInfo;
  busy: boolean;
  error?: string;
  onSubmit: (name: string) => void;
}) {
  const [name, setName] = useState(client.name ?? "");
  const reported = client.reported_name?.trim();

  return (
    <form
      onSubmit={(e) => {
        e.preventDefault();
        onSubmit(name.trim());
      }}
    >
      <DialogHeader>
        <DialogTitle>Rename client</DialogTitle>
        <DialogDescription>
          The new name stays when the client reconnects. Leave it empty to use the name the
          client reports.
        </DialogDescription>
      </DialogHeader>

      <FieldGroup className="py-4">
        <Field>
          <FieldLabel htmlFor="client-name">Name</FieldLabel>
          <Input
            id="client-name"
            value={name}
            onChange={(e) => setName(e.target.value)}
            placeholder={reported || "seoul-edge-01"}
            spellCheck={false}
            autoComplete="off"
            autoFocus
          />
          <FieldDescription>
            {reported ? (
              <>
                Reported by the client: <span className="font-mono">{reported}</span>
              </>
            ) : (
              "This client has not reported a name since it last registered."
            )}
          </FieldDescription>
        </Field>
        {error && (
          <Alert variant="destructive">
            <TriangleAlertIcon />
            <AlertTitle>The client was not renamed</AlertTitle>
            <AlertDescription>{error}</AlertDescription>
          </Alert>
        )}
      </FieldGroup>

      <DialogFooter>
        <DialogClose asChild>
          <Button type="button" variant="outline">
            Cancel
          </Button>
        </DialogClose>
        <Button type="submit" disabled={busy}>
          {name.trim() ? "Rename" : "Use reported name"}
        </Button>
      </DialogFooter>
    </form>
  );
}
