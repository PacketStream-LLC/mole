import { TriangleAlertIcon } from "lucide-react";
import { useState } from "react";
import type { ReactNode } from "react";

import { displayName } from "@/api/health";
import type { ClientInfo } from "@/api/types";
import { Alert, AlertDescription, AlertTitle } from "@/components/reui/alert";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Empty, EmptyDescription, EmptyHeader, EmptyTitle } from "@/components/ui/empty";
import {
  Field,
  FieldContent,
  FieldDescription,
  FieldGroup,
  FieldLabel,
  FieldTitle,
} from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Skeleton } from "@/components/ui/skeleton";
import { Spinner } from "@/components/ui/spinner";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";

export interface TunnelValues {
  client_id: string;
  name: string;
  target: string;
  mode: string;
  /** protocol is absent for TCP, which towers from before UDP expect. */
  protocol?: "tcp" | "udp";
  direct_only: boolean;
}

export interface TunnelInitial extends TunnelValues {
  id: string;
}

/**
 * TunnelDialog creates or edits a tunnel. The tower records it and pushes the assignment
 * to the client, so the client needs no configuration file.
 *
 * It is a dialog because an inline form pushed the listing down the page and opened
 * off-screen on narrow viewports.
 */
export function TunnelDialog({
  open,
  clients,
  pinnedClient,
  initial,
  loading = false,
  loadError,
  busy,
  error,
  onSubmit,
  onClose,
}: {
  open: boolean;
  clients: ClientInfo[];
  /** pinnedClient is set when creation is scoped to a client detail route. */
  pinnedClient?: ClientInfo;
  /** initial is set when editing; absent when creating. */
  initial?: TunnelInitial;
  /** loading covers the edit case, where the target arrives in its own request. */
  loading?: boolean;
  /** loadError replaces the form: without the current values there is nothing to edit. */
  loadError?: string;
  busy: boolean;
  error?: string;
  onSubmit: (values: TunnelValues) => void;
  onClose: () => void;
}) {
  const editing = initial !== undefined;
  const pinnedCreateClient = editing ? undefined : pinnedClient;

  const title = editing ? "Edit tunnel" : "Add tunnel";
  const description = pinnedCreateClient
    ? `Publishes an address on ${displayName(pinnedCreateClient)} through the tower.`
    : "Publishes an address on the client's machine through the tower.";

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next) onClose();
      }}
    >
      <DialogContent className="sm:max-w-lg">
        {loadError ? (
          <Shell title={title} description={description}>
            <Alert variant="destructive">
              <TriangleAlertIcon />
              <AlertTitle>That tunnel could not be loaded</AlertTitle>
              <AlertDescription>{loadError}</AlertDescription>
            </Alert>
          </Shell>
        ) : loading ? (
          <Shell title={title} description={description}>
            <Loading />
          </Shell>
        ) : clients.length === 0 ? (
          <Shell title={title} description={description}>
            <NoClients />
          </Shell>
        ) : (
          <TunnelFields
            // Remounting on the record drops stale field state when the dialog is
            // reused for a different tunnel.
            key={initial?.id ?? "new"}
            title={title}
            description={description}
            clients={clients}
            initial={initial}
            pinnedClient={pinnedCreateClient}
            busy={busy}
            error={error}
            onSubmit={onSubmit}
          />
        )}
      </DialogContent>
    </Dialog>
  );
}

/** Shell is the dialog minus the form, for the states that have no fields to submit. */
function Shell({
  title,
  description,
  children,
}: {
  title: string;
  description: string;
  children: ReactNode;
}) {
  return (
    <>
      <DialogHeader>
        <DialogTitle>{title}</DialogTitle>
        <DialogDescription>{description}</DialogDescription>
      </DialogHeader>
      {children}
      <DialogFooter>
        <DialogClose asChild>
          <Button variant="outline">Close</Button>
        </DialogClose>
      </DialogFooter>
    </>
  );
}

/** Loading holds the dialog's shape while the target is read. */
function Loading() {
  return (
    <div className="flex flex-col gap-5 py-4" aria-busy>
      {[0, 1, 2].map((i) => (
        <div key={i} className="flex flex-col gap-2">
          <Skeleton className="h-4 w-16" />
          <Skeleton className="h-9 w-full" />
        </div>
      ))}
    </div>
  );
}

/** NoClients replaces the form when no client exists to serve a tunnel. */
function NoClients() {
  return (
    <Empty className="border">
      <EmptyHeader>
        <EmptyTitle>No client to serve it</EmptyTitle>
        <EmptyDescription>
          A tunnel forwards to an address on a client's own machine. Connect a client,
          then define what it publishes.
        </EmptyDescription>
      </EmptyHeader>
    </Empty>
  );
}

function TunnelFields({
  title,
  description,
  clients,
  initial,
  pinnedClient,
  busy,
  error,
  onSubmit,
}: {
  title: string;
  description: string;
  clients: ClientInfo[];
  initial?: TunnelInitial;
  pinnedClient?: ClientInfo;
  busy: boolean;
  error?: string;
  onSubmit: (values: TunnelValues) => void;
}) {
  const editing = initial !== undefined;

  const [clientID, setClientID] = useState(
    initial?.client_id ?? pinnedClient?.id ?? "",
  );
  const [name, setName] = useState(initial?.name ?? "");
  const [target, setTarget] = useState(initial?.target ?? "");
  const [mode, setMode] = useState(initial?.mode ?? "direct");
  const [protocol, setProtocol] = useState(initial?.protocol ?? "tcp");
  const [directOnly, setDirectOnly] = useState(initial?.direct_only ?? false);

  const canSubmit = clientID !== "" && name.trim() !== "" && target.trim() !== "" && !busy;

  return (
    <form
      onSubmit={(e) => {
        e.preventDefault();
        if (!canSubmit) return;
        onSubmit({
          client_id: clientID,
          name: name.trim(),
          target: target.trim(),
          mode,
          protocol: protocol === "udp" ? "udp" : undefined,
          // A relayed tunnel has no peer-to-peer path to insist on, and the tower rejects the pair.
          direct_only: mode === "direct" && directOnly,
        });
      }}
    >
      <DialogHeader>
        <DialogTitle>{title}</DialogTitle>
        <DialogDescription>{description}</DialogDescription>
      </DialogHeader>

      <FieldGroup className="py-4">
        {!pinnedClient && (
          <Field>
            <FieldLabel htmlFor="tunnel-client">Client</FieldLabel>
            <Select
              value={clientID}
              onValueChange={setClientID}
              // The client owns the target address, so an edit cannot move a tunnel to
              // another client.
              disabled={editing}
            >
              <SelectTrigger id="tunnel-client">
                <SelectValue placeholder="Select a client" />
              </SelectTrigger>
              <SelectContent>
                <SelectGroup>
                  {clients.map((c) => (
                    <SelectItem key={c.id} value={c.id}>
                      {displayName(c)}
                      {c.connected ? "" : " — offline"}
                    </SelectItem>
                  ))}
                </SelectGroup>
              </SelectContent>
            </Select>
            {editing && (
              <FieldDescription>
                Fixed: the target address belongs to this machine.
              </FieldDescription>
            )}
          </Field>
        )}

        <Field>
          <FieldLabel htmlFor="tunnel-name">Name</FieldLabel>
          <Input
            id="tunnel-name"
            value={name}
            onChange={(e) => setName(e.target.value)}
            placeholder="web"
            spellCheck={false}
            autoComplete="off"
            required
          />
          <FieldDescription>Unique for this client.</FieldDescription>
        </Field>

        <Field>
          <FieldLabel htmlFor="tunnel-target">Target</FieldLabel>
          <Input
            id="tunnel-target"
            value={target}
            onChange={(e) => setTarget(e.target.value)}
            placeholder="127.0.0.1:8080"
            spellCheck={false}
            autoComplete="off"
            className="font-mono"
            required
          />
          <FieldDescription>
            The address on the client's own machine. Never shown to consumers.
          </FieldDescription>
        </Field>

        <Field>
          <FieldTitle id="tunnel-protocol">Protocol</FieldTitle>
          <ToggleGroup
            type="single"
            value={protocol}
            onValueChange={(next) => {
              if (next) setProtocol(next as "tcp" | "udp");
            }}
            variant="outline"
            aria-labelledby="tunnel-protocol"
            className="w-full *:flex-1"
            disabled={editing}
          >
            <ToggleGroupItem value="tcp">TCP</ToggleGroupItem>
            <ToggleGroupItem value="udp">UDP</ToggleGroupItem>
          </ToggleGroup>
          <FieldDescription>
            {editing
              ? "Fixed: add another tunnel for the other protocol."
              : "What the target speaks. It cannot be changed later."}
          </FieldDescription>
        </Field>

        <Field>
          <FieldTitle id="tunnel-mode">Mode</FieldTitle>
          {/* Two choices, so both stay visible with their trade-off. */}
          <ToggleGroup
            type="single"
            value={mode}
            onValueChange={(next) => {
              if (next) setMode(next);
            }}
            variant="outline"
            aria-labelledby="tunnel-mode"
            className="w-full *:flex-1"
          >
            <ToggleGroupItem value="relayed">Relayed</ToggleGroupItem>
            <ToggleGroupItem value="direct">Direct</ToggleGroupItem>
          </ToggleGroup>
          <FieldDescription>
            {mode === "direct"
              ? directOnly
                ? "Peer to peer only."
                : "Peer to peer where the network allows it, falling back to a server."
              : "Always carried by a server."}
          </FieldDescription>
        </Field>

        {mode === "direct" && (
          <Field orientation="horizontal">
            <Checkbox
              id="tunnel-direct-only"
              checked={directOnly}
              onCheckedChange={(v) => setDirectOnly(v === true)}
            />
            <FieldContent>
              <FieldLabel htmlFor="tunnel-direct-only" className="font-normal">
                Never fall back to relayed
              </FieldLabel>
              <FieldDescription>
                If a peer-to-peer connection cannot be made, the connection fails instead
                of going through a mole server.
              </FieldDescription>
            </FieldContent>
          </Field>
        )}

        {error && (
          <Alert variant="destructive">
            <TriangleAlertIcon />
            <AlertTitle>That tunnel was not saved</AlertTitle>
            <AlertDescription>{error}</AlertDescription>
          </Alert>
        )}
      </FieldGroup>

      <DialogFooter>
        <DialogClose asChild>
          <Button type="button" variant="outline" disabled={busy}>
            Cancel
          </Button>
        </DialogClose>
        <Button type="submit" disabled={!canSubmit}>
          {busy && <Spinner data-icon="inline-start" />}
          {busy ? "Saving…" : editing ? "Save" : "Add tunnel"}
        </Button>
      </DialogFooter>
    </form>
  );
}
