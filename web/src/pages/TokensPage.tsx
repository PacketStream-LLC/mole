import { CheckIcon, CopyIcon, PlusIcon, TrashIcon, TriangleAlertIcon } from "lucide-react";
import { useState } from "react";

import { useCreateToken, useRevokeToken, useTokens, useTowerInfo } from "@/api/hooks";
import type { TokenInfo } from "@/api/types";
import { ConfirmButton } from "@/components/ConfirmButton";
import { DataTable, EmptyState, type Column } from "@/components/DataTable";
import { Page } from "@/components/Page";
import { Status } from "@/components/Status";
import { Alert, AlertDescription, AlertTitle } from "@/components/reui/alert";
import { Badge } from "@/components/reui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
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
import { Field, FieldDescription, FieldGroup, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Spinner } from "@/components/ui/spinner";

/**
 * TokensPage manages the credentials agents authenticate with.
 *
 * A server is not a person and cannot sign in, so it needs a long-lived token. Minting
 * one per server is what makes a credential revocable on its own -- and it is what lets a
 * deployment stop reusing the seed token, which is shared and cannot be revoked
 * individually.
 */
export function TokensPage() {
  const info = useTowerInfo();
  const canManage = info.data?.token_management === true && info.data?.token_admin === true;
  const tokens = useTokens(canManage);

  const create = useCreateToken();
  const revoke = useRevokeToken();

  const [adding, setAdding] = useState(false);
  const [label, setLabel] = useState("");
  const [admin, setAdmin] = useState(true);
  // The minted value, held only until the operator dismisses it. Nothing recovers it
  // afterwards, so it is shown once and never stored.
  const [minted, setMinted] = useState<string | null>(null);

  const closeCreateDialog = () => {
    setAdding(false);
    create.reset();
  };

  if (info.isPending) return <Page>{null}</Page>;

  if (!info.data?.token_management) {
    return (
      <Page>
        <Card>
          <CardContent>
            <Empty className="border-0">
              <EmptyHeader>
                <EmptyTitle>Credentials come from your identity provider</EmptyTitle>
                <EmptyDescription>
                  This tower does not issue its own agent tokens, so there is nothing
                  here to manage.
                </EmptyDescription>
              </EmptyHeader>
            </Empty>
          </CardContent>
        </Card>
      </Page>
    );
  }

  if (!canManage) {
    return (
      <Page>
        <Card>
          <CardContent>
            <Empty className="border-0">
              <EmptyHeader>
                <EmptyTitle>Admin access required</EmptyTitle>
                <EmptyDescription>
                  An agent token authenticates without a person present, so minting one
                  requires an admin account.
                </EmptyDescription>
              </EmptyHeader>
            </Empty>
          </CardContent>
        </Card>
      </Page>
    );
  }

  const columns: Column<TokenInfo>[] = [
    {
      key: "label",
      header: "Token",
      render: (t) => (
        <div className="flex flex-col gap-0.5">
          <span className="flex flex-wrap items-center gap-2 font-medium">
            {t.label || <span className="text-muted-foreground">unlabelled</span>}
            {t.self && (
              <Badge variant="secondary" size="sm" className="font-normal">
                this session
              </Badge>
            )}
          </span>
          <span className="text-muted-foreground font-mono text-xs">{t.id}</span>
        </div>
      ),
    },
    {
      key: "admin",
      header: "Reach",
      nowrap: true,
      // Admin reach is the fact worth seeing at a glance: such a token can reach every
      // owner's resources, so it is called out rather than shown as ordinary.
      render: (t) =>
        t.admin ? <Status tone="warn">admin</Status> : <Status tone="idle">owner-scoped</Status>,
    },
    {
      key: "owner",
      header: "Owner",
      optional: true,
      render: (t) =>
        t.owner_id ? (
          <span className="font-mono text-xs">{t.owner_id}</span>
        ) : (
          <span className="text-muted-foreground">—</span>
        ),
    },
    {
      key: "created",
      header: "Created",
      optional: true,
      secondary: true,
      nowrap: true,
      render: (t) => (
        <span className="text-muted-foreground text-sm">
          {new Date(t.created_at).toLocaleString()}
        </span>
      ),
    },
    {
      key: "actions",
      header: "",
      align: "end",
      render: (t) => (
        <div className="flex justify-end">
          <ConfirmButton
            label="Revoke"
            icon={<TrashIcon data-icon="inline-start" />}
            title={`Revoke token ${t.label || t.id}?`}
            description="Any agent using it stops working immediately, and a revoked token cannot be restored."
            confirmLabel="Revoke token"
            // Revoking the credential making this request would strand the caller, and
            // unlike signing out there is no way to undo it. The API refuses it; saying
            // so here is better than offering a control that fails.
            disabled={revoke.isPending || t.self}
            reason={t.self ? "This is the credential you are signed in with" : undefined}
            onConfirm={() => revoke.mutate(t.id)}
          />
        </div>
      ),
    },
  ];

  return (
    <Page
      description="The credentials agents authenticate with. Mint one per server so a single server can be revoked without rotating anything else."
      actions={
        <Button onClick={() => setAdding(true)}>
          <PlusIcon data-icon="inline-start" />
          Mint token
        </Button>
      }
    >
      {minted && <Minted value={minted} onDismiss={() => setMinted(null)} />}

      {revoke.error && (
        <Alert variant="destructive">
          <TriangleAlertIcon />
          <AlertTitle>That token was not revoked</AlertTitle>
          <AlertDescription>{revoke.error.message}</AlertDescription>
        </Alert>
      )}

      <Dialog
        open={adding}
        onOpenChange={(next) => {
          if (next) {
            setAdding(true);
            return;
          }
          closeCreateDialog();
        }}
      >
        <DialogContent className="sm:max-w-lg">
          <form
            onSubmit={(e) => {
              e.preventDefault();
              create.mutate(
                { label: label.trim(), admin },
                {
                  onSuccess: (created) => {
                    setMinted(created.value);
                    setLabel("");
                    closeCreateDialog();
                  },
                },
              );
            }}
          >
            <DialogHeader>
              <DialogTitle>Mint an agent token</DialogTitle>
              <DialogDescription>
                Registering a server requires admin, which is the usual reason to mint one.
              </DialogDescription>
            </DialogHeader>
            <FieldGroup className="py-4">
              <Field>
                <FieldLabel htmlFor="token-label">Label</FieldLabel>
                <Input
                  id="token-label"
                  value={label}
                  onChange={(e) => setLabel(e.target.value)}
                  placeholder="server-1"
                  autoComplete="off"
                  spellCheck={false}
                  autoFocus
                />
                <FieldDescription>
                  Which agent this is for. It is what makes a listing actionable.
                </FieldDescription>
              </Field>

              <Field orientation="horizontal">
                <Checkbox
                  id="token-admin"
                  checked={admin}
                  onCheckedChange={(v) => setAdmin(v === true)}
                />
                <FieldLabel htmlFor="token-admin" className="font-normal">
                  Admin — can reach every owner's clients and tunnels
                </FieldLabel>
              </Field>

              {create.error && (
                <Alert variant="destructive">
                  <TriangleAlertIcon />
                  <AlertTitle>That token was not minted</AlertTitle>
                  <AlertDescription>{create.error.message}</AlertDescription>
                </Alert>
              )}
            </FieldGroup>
            <DialogFooter>
              <DialogClose asChild>
                <Button type="button" variant="outline" disabled={create.isPending}>
                  Cancel
                </Button>
              </DialogClose>
              <Button type="submit" disabled={create.isPending}>
                {create.isPending && <Spinner data-icon="inline-start" />}
                {create.isPending ? "Minting…" : "Mint token"}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      <DataTable
        columns={columns}
        rows={tokens.data?.tokens ?? []}
        rowKey={(t) => t.id}
        isLoading={tokens.isLoading}
        error={tokens.error}
        empty={
          <EmptyState
            title="No agent tokens"
            body="Mint one per server. Until then a server has no credential of its own, and can only use the seed token."
            hint="mole-server tokens add --admin --label server-1"
          />
        }
      />
    </Page>
  );
}

/**
 * Minted shows a freshly created token once.
 *
 * Copying is offered as a control because the value is long, unmemorable, and
 * unrecoverable: a failed manual selection means minting again.
 */
function Minted({ value, onDismiss }: { value: string; onDismiss: () => void }) {
  const [copied, setCopied] = useState(false);

  return (
    <Card className="border-warning/40">
      <CardHeader>
        <CardTitle>Copy this token now</CardTitle>
        <CardDescription>
          It is shown once. Nothing recovers it afterwards, so a token that is lost has
          to be replaced.
        </CardDescription>
      </CardHeader>
      <CardContent className="flex flex-col gap-3">
        <code className="bg-muted text-foreground rounded-md px-3 py-2 font-mono text-sm break-all">
          {value}
        </code>
        <div className="flex gap-2">
          <Button
            variant="outline"
            onClick={() => {
              void navigator.clipboard.writeText(value).then(() => {
                setCopied(true);
                window.setTimeout(() => setCopied(false), 2000);
              });
            }}
          >
            {copied ? (
              <CheckIcon data-icon="inline-start" />
            ) : (
              <CopyIcon data-icon="inline-start" />
            )}
            {copied ? "Copied" : "Copy"}
          </Button>
          <Button variant="ghost" onClick={onDismiss}>
            Done
          </Button>
        </div>
      </CardContent>
    </Card>
  );
}
