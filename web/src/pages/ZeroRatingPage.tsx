import { PlusIcon, TriangleAlertIcon } from "lucide-react";
import { useState } from "react";

import {
  useClients,
  useServers,
  useSetZeroRating,
  useTowerInfo,
  useZeroRatings,
  type ZeroRatingKind,
} from "@/api/hooks";
import type { ZeroRatingInfo } from "@/api/types";
import { DataTable, EmptyState, type Column } from "@/components/DataTable";
import { Page } from "@/components/Page";
import { publicServerWarning } from "@/components/ZeroRatingButton";
import { Alert, AlertDescription, AlertTitle } from "@/components/reui/alert";
import { Badge } from "@/components/reui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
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
import { Field, FieldDescription, FieldGroup, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Spinner } from "@/components/ui/spinner";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";

const covers: Record<ZeroRatingKind, string> = {
  client: "Everything this client consumes or exports.",
  server: "Everything this server carries or consumes.",
  user: "Every client signed in with this account, now or later, consuming or exporting.",
};

/**
 * ZeroRatingPage lists who is exempt from relay billing. A client or server can also be
 * exempted from its own page; a user only here.
 */
export function ZeroRatingPage() {
  const info = useTowerInfo();
  const isAdmin = info.data?.admin === true;
  const ratings = useZeroRatings(isAdmin);
  const remove = useSetZeroRating();
  const [adding, setAdding] = useState(false);

  if (info.isPending) return <Page>{null}</Page>;

  if (!isAdmin) {
    return (
      <Page>
        <Card>
          <CardContent>
            <Empty className="border-0">
              <EmptyHeader>
                <EmptyTitle>Admin access required</EmptyTitle>
                <EmptyDescription>
                  Who is exempt from relay billing is the operator&apos;s decision.
                </EmptyDescription>
              </EmptyHeader>
            </Empty>
          </CardContent>
        </Card>
      </Page>
    );
  }

  const columns: Column<ZeroRatingInfo>[] = [
    {
      key: "who",
      header: "Exempt",
      render: (z) => (
        <div className="flex flex-col gap-0.5">
          <span className="flex flex-wrap items-center gap-2 font-medium">
            <span className="whitespace-normal break-all">{z.name?.trim() || z.id}</span>
            <Badge variant="secondary" size="sm">
              {z.kind}
            </Badge>
          </span>
          {z.name?.trim() && (
            <span className="text-muted-foreground font-mono text-xs whitespace-normal break-all">{z.id}</span>
          )}
        </div>
      ),
    },
    {
      key: "note",
      header: "Note",
      render: (z) =>
        z.note ? (
          <span className="block min-w-24 whitespace-normal wrap-anywhere">{z.note}</span>
        ) : (
          <span className="text-muted-foreground">—</span>
        ),
    },
    {
      key: "since",
      header: "Since",
      optional: true,
      secondary: true,
      nowrap: true,
      render: (z) => (
        <span className="text-muted-foreground text-sm">
          {new Date(z.created_at).toLocaleString()}
          {z.created_by && ` by ${z.created_by}`}
        </span>
      ),
    },
    {
      key: "actions",
      header: "",
      align: "end",
      render: (z) => (
        <Button
          variant="outline"
          size="sm"
          disabled={remove.isPending}
          onClick={() => remove.mutate({ on: false, kind: z.kind as ZeroRatingKind, id: z.id })}
        >
          Bill again
        </Button>
      ),
    },
  ];

  return (
    <Page
      description="Relayed traffic counts against the owner of a tunnel, whoever consumes it. Sessions that involve anyone listed here do not, and keep working when the owner's quota is used up. Changes apply to new sessions."
      actions={
        <Button onClick={() => setAdding(true)}>
          <PlusIcon data-icon="inline-start" />
          Add exemption
        </Button>
      }
    >
      {remove.error && (
        <Alert variant="destructive">
          <TriangleAlertIcon />
          <AlertTitle>That exemption was not removed</AlertTitle>
          <AlertDescription>{remove.error.message}</AlertDescription>
        </Alert>
      )}

      {/* Mounted only while open, so it starts blank every time. */}
      {adding && <AddDialog onClose={() => setAdding(false)} />}

      <DataTable
        columns={columns}
        rows={ratings.data?.zero_ratings ?? []}
        rowKey={(z) => `${z.kind} ${z.id}`}
        isLoading={ratings.isLoading}
        error={ratings.error}
        empty={
          <EmptyState
            title="Nothing is zero-rated"
            body="Add a service of your own that connects to other people's tunnels, so they are not billed for it."
            hint={'mole-server zero-rating add user <user-id> --note "front proxies"'}
          />
        }
      />
    </Page>
  );
}

function AddDialog({ onClose }: { onClose: () => void }) {
  const clients = useClients();
  const servers = useServers();
  const add = useSetZeroRating();

  const [kind, setKind] = useState<ZeroRatingKind>("user");
  const [id, setId] = useState("");
  const [note, setNote] = useState("");

  const list = kind === "client" ? clients : servers;
  const choices =
    (kind === "client" ? clients.data?.clients : servers.data?.servers) ?? [];
  const server = kind === "server" ? servers.data?.servers?.find((s) => s.id === id) : undefined;
  const warning = server && publicServerWarning(server);

  return (
    <Dialog open onOpenChange={(next) => !next && onClose()}>
      <DialogContent className="sm:max-w-lg">
        <form
          onSubmit={(e) => {
            e.preventDefault();
            add.mutate({ on: true, kind, id: id.trim(), note: note.trim() }, { onSuccess: onClose });
          }}
        >
          <DialogHeader>
            <DialogTitle>Exempt from relay billing</DialogTitle>
            <DialogDescription>
              The tunnel owners it connects to stop paying for that traffic.
            </DialogDescription>
          </DialogHeader>
          <FieldGroup className="py-4">
            <Field>
              <FieldLabel id="zero-kind">What to exempt</FieldLabel>
              <ToggleGroup
                type="single"
                variant="outline"
                value={kind}
                aria-labelledby="zero-kind"
                onValueChange={(next) => {
                  if (!next) return;
                  setKind(next as ZeroRatingKind);
                  setId("");
                }}
              >
                <ToggleGroupItem value="user">User</ToggleGroupItem>
                <ToggleGroupItem value="client">Client</ToggleGroupItem>
                <ToggleGroupItem value="server">Server</ToggleGroupItem>
              </ToggleGroup>
              <FieldDescription>{covers[kind]}</FieldDescription>
            </Field>

            <Field>
              <FieldLabel htmlFor="zero-id">
                {kind === "user" ? "User ID" : kind === "client" ? "Client" : "Server"}
              </FieldLabel>
              {kind === "user" ? (
                <>
                  <Input
                    id="zero-id"
                    value={id}
                    onChange={(e) => setId(e.target.value)}
                    autoComplete="off"
                    spellCheck={false}
                    className="font-mono"
                  />
                  <FieldDescription>
                    The ID your sign-in provider gives the account. A connected client&apos;s page
                    shows it as &ldquo;Signed in as&rdquo;.
                  </FieldDescription>
                </>
              ) : (
                <>
                  <Select value={id} onValueChange={setId}>
                    <SelectTrigger id="zero-id">
                      <SelectValue placeholder={list.isPending ? "Loading…" : `Select a ${kind}`} />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectGroup>
                        {choices.map((c) => (
                          <SelectItem key={c.id} value={c.id}>
                            {c.name?.trim() || "unnamed"}
                            <span className="text-muted-foreground font-mono text-xs">
                              {c.id.slice(0, 8)}
                            </span>
                          </SelectItem>
                        ))}
                      </SelectGroup>
                    </SelectContent>
                  </Select>
                  {list.error && (
                    <FieldDescription className="text-down">
                      The {kind}s could not be read: {list.error.message}
                    </FieldDescription>
                  )}
                </>
              )}
            </Field>

            {warning && (
              <Alert variant="destructive">
                <TriangleAlertIcon />
                <AlertTitle>Clients may be able to choose this server</AlertTitle>
                <AlertDescription>{warning}</AlertDescription>
              </Alert>
            )}

            <Field>
              <FieldLabel htmlFor="zero-note">Note</FieldLabel>
              <Input
                id="zero-note"
                value={note}
                maxLength={255}
                onChange={(e) => setNote(e.target.value)}
                autoComplete="off"
              />
              <FieldDescription>Why, for whoever reads this list later.</FieldDescription>
            </Field>

            {add.error && (
              <Alert variant="destructive">
                <TriangleAlertIcon />
                <AlertTitle>That was not exempted</AlertTitle>
                <AlertDescription>{add.error.message}</AlertDescription>
              </Alert>
            )}
          </FieldGroup>
          <DialogFooter>
            <DialogClose asChild>
              <Button type="button" variant="outline" disabled={add.isPending}>
                Cancel
              </Button>
            </DialogClose>
            <Button type="submit" disabled={add.isPending || id.trim() === ""}>
              {add.isPending && <Spinner data-icon="inline-start" />}
              {add.isPending ? "Exempting…" : "Zero-rate"}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
