import {
  CircleCheckIcon,
  KeyRoundIcon,
  PlusIcon,
  ShieldIcon,
  TrashIcon,
  TriangleAlertIcon,
} from "lucide-react";
import { useState } from "react";

import {
  useCreateUser,
  useDeleteUser,
  useSetUserAdmin,
  useSetUserPassword,
  useTowerInfo,
  useUsers,
} from "@/api/hooks";
import type { UserInfo as User } from "@/api/types";
import { ConfirmButton } from "@/components/ConfirmButton";
import { DataTable, EmptyState, type Column } from "@/components/DataTable";
import { Page } from "@/components/Page";
import { RowActions } from "@/components/RowActions";
import { Status } from "@/components/Status";
import { Alert, AlertDescription, AlertTitle } from "@/components/reui/alert";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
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
import { Skeleton } from "@/components/ui/skeleton";
import { Spinner } from "@/components/ui/spinner";

// Mirrors the provider's own minimum so the form can say no before a round trip.
const MIN_PASSWORD = 8;

export function UsersPage() {
  const info = useTowerInfo();
  const canManage = info.data?.user_management === true && info.data?.account_admin === true;
  const users = useUsers(canManage);

  const create = useCreateUser();
  const del = useDeleteUser();
  const setAdmin = useSetUserAdmin();
  const setPassword = useSetUserPassword();

  const [username, setUsername] = useState("");
  const [password, setPassword_] = useState("");
  const [admin, setAdmin_] = useState(false);
  const [formError, setFormError] = useState("");
  const [adding, setAdding] = useState(false);
  // Held at page level so one dialog serves every row, rather than one per row.
  const [resetting, setResetting] = useState<User | null>(null);

  // The signed-in account is excluded from destructive actions: the server refuses
  // them anyway, so disabling the controls explains why instead of erroring.
  const selfID = info.data?.user_id;

  if (info.isLoading) {
    return (
      <Page>
        <Skeleton className="h-64 w-full rounded-xl" />
      </Page>
    );
  }

  if (info.data?.user_management !== true) {
    return (
      <Page>
        <Card>
          <CardContent>
            <Empty className="border-0">
              <EmptyHeader>
                <EmptyTitle>Accounts live in your identity provider</EmptyTitle>
                <EmptyDescription>
                  This tower authenticates against
                  {info.data?.provider
                    ? ` ${info.data.provider}`
                    : " an external provider"}
                  , which owns its accounts. Manage them there.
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
                  Managing accounts requires an admin account.
                </EmptyDescription>
              </EmptyHeader>
            </Empty>
          </CardContent>
        </Card>
      </Page>
    );
  }

  const closeCreateDialog = () => {
    setAdding(false);
    setFormError("");
    create.reset();
  };

  const onCreate = (e: React.FormEvent) => {
    e.preventDefault();
    setFormError("");
    if (username.trim() === "") {
      setFormError("A username is required.");
      return;
    }
    if (password.length < MIN_PASSWORD) {
      setFormError(`The password must be at least ${MIN_PASSWORD} characters.`);
      return;
    }
    create.mutate(
      { username: username.trim(), password, admin },
      {
        onSuccess: () => {
          setUsername("");
          setPassword_("");
          setAdmin_(false);
          closeCreateDialog();
        },
      },
    );
  };

  const columns: Column<User>[] = [
    {
      key: "username",
      header: "Account",
      render: (u) => (
        <div className="flex flex-col gap-0.5">
          <span className="font-medium">
            {u.username}
            {u.id === selfID && (
              <span className="text-muted-foreground font-normal"> (you)</span>
            )}
          </span>
          <span className="text-muted-foreground font-mono text-xs">{u.id}</span>
        </div>
      ),
    },
    {
      key: "role",
      header: "Role",
      nowrap: true,
      render: (u) =>
        u.admin ? <Status tone="warn">Admin</Status> : <Status tone="idle">User</Status>,
    },
    {
      key: "created",
      header: "Created",
      optional: true,
      secondary: true,
      nowrap: true,
      render: (u) => (
        <span className="text-muted-foreground text-sm">
          {new Date(u.created_at).toLocaleDateString()}
        </span>
      ),
    },
    {
      key: "actions",
      header: "",
      align: "end",
      render: (u) => (
        <RowActions
          secondary={[
            {
              label: u.admin ? "Revoke admin" : "Make admin",
              icon: <ShieldIcon />,
              // The server refuses to let an admin demote themselves, so the option is
              // withheld rather than offered and then rejected.
              disabled: setAdmin.isPending || u.id === selfID,
              onSelect: () => setAdmin.mutate({ id: u.id, admin: !u.admin }),
            },
            {
              label: "Reset password",
              icon: <KeyRoundIcon />,
              disabled: setPassword.isPending,
              onSelect: () => setResetting(u),
            },
          ]}
          primary={
            <ConfirmButton
              label="Delete"
              icon={<TrashIcon data-icon="inline-start" />}
              title={`Delete user ${u.username}?`}
              description="This also ends their sessions. Clients and tunnels they own stay on the tower."
              confirmLabel="Delete account"
              disabled={del.isPending || u.id === selfID}
              reason={
                u.id === selfID ? "You cannot delete the account you are using" : undefined
              }
              onConfirm={() => del.mutate(u.id)}
            />
          }
        />
      ),
    },
  ];

  const actionError = del.error ?? setAdmin.error ?? setPassword.error;

  return (
    <Page
      description="Local accounts owned by this tower. An admin can manage accounts and see every owner's clients and tunnels."
      actions={
        <Button onClick={() => setAdding(true)}>
          <PlusIcon data-icon="inline-start" />
          Add account
        </Button>
      }
    >
      {actionError && (
        <Alert variant="destructive">
          <TriangleAlertIcon />
          <AlertTitle>That change was not applied</AlertTitle>
          <AlertDescription>{actionError.message}</AlertDescription>
        </Alert>
      )}
      {setPassword.isSuccess && !setPassword.isPending && (
        <Alert variant="success">
          <CircleCheckIcon />
          <AlertTitle>Password updated</AlertTitle>
          <AlertDescription>That account's sessions were ended.</AlertDescription>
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
          <form onSubmit={onCreate}>
            <DialogHeader>
              <DialogTitle>Add an account</DialogTitle>
              <DialogDescription>
                Creates a local account owned by this tower.
              </DialogDescription>
            </DialogHeader>
            <FieldGroup className="py-4">
              <div className="grid gap-4 sm:grid-cols-2">
                <Field>
                  <FieldLabel htmlFor="new-username">Username</FieldLabel>
                  <Input
                    id="new-username"
                    value={username}
                    onChange={(e) => setUsername(e.target.value)}
                    autoComplete="off"
                    spellCheck={false}
                    autoFocus
                  />
                </Field>
                <Field>
                  <FieldLabel htmlFor="new-password">Password</FieldLabel>
                  <Input
                    id="new-password"
                    type="password"
                    value={password}
                    onChange={(e) => setPassword_(e.target.value)}
                    autoComplete="new-password"
                  />
                  <FieldDescription>
                    At least {MIN_PASSWORD} characters.
                  </FieldDescription>
                </Field>
              </div>

              <Field orientation="horizontal">
                <Checkbox
                  id="new-admin"
                  checked={admin}
                  onCheckedChange={(v) => setAdmin_(v === true)}
                />
                <FieldLabel htmlFor="new-admin" className="font-normal">
                  Admin — can manage accounts and see every owner's clients and tunnels
                </FieldLabel>
              </Field>

              {(formError || create.error) && (
                <Alert variant="destructive">
                  <TriangleAlertIcon />
                  <AlertTitle>That account was not created</AlertTitle>
                  <AlertDescription>
                    {formError || create.error?.message}
                  </AlertDescription>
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
                {create.isPending ? "Adding…" : "Add user"}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      <DataTable
        columns={columns}
        rows={users.data?.users ?? []}
        rowKey={(u) => u.id}
        isLoading={users.isLoading}
        error={users.error}
        empty={
          <EmptyState
            title="No local accounts"
            body="Add one here, or create it from the command line on the tower host."
            hint="mole-server users add alice --admin"
          />
        }
      />

      <ResetPassword
        user={resetting}
        busy={setPassword.isPending}
        onClose={() => setResetting(null)}
        onSubmit={(next) =>
          resetting && setPassword.mutate({ id: resetting.id, password: next })
        }
      />
    </Page>
  );
}

/**
 * ResetPassword collects the new password in a dialog.
 *
 * Setting a password also ends that account's sessions, so the dialog says so before
 * the field rather than after the fact.
 */
function ResetPassword({
  user,
  busy,
  onClose,
  onSubmit,
}: {
  /** The account being reset, or null when the dialog is closed. */
  user: User | null;
  busy: boolean;
  onClose: () => void;
  onSubmit: (password: string) => void;
}) {
  const [value, setValue] = useState("");

  const short = value.length > 0 && value.length < MIN_PASSWORD;
  const canSubmit = value.length >= MIN_PASSWORD && !busy;

  return (
    <Dialog
      open={user !== null}
      onOpenChange={(next) => {
        if (!next) {
          setValue("");
          onClose();
        }
      }}
    >
      <DialogContent className="sm:max-w-md">
        <form
          onSubmit={(e) => {
            e.preventDefault();
            if (!canSubmit) return;
            onSubmit(value);
            setValue("");
            onClose();
          }}
        >
          <DialogHeader>
            <DialogTitle>Reset password for {user?.username}</DialogTitle>
            <DialogDescription>
              This also signs the account out everywhere.
            </DialogDescription>
          </DialogHeader>
          <FieldGroup className="py-4">
            <Field data-invalid={short || undefined}>
              <FieldLabel htmlFor="reset-password">New password</FieldLabel>
              <Input
                id="reset-password"
                type="password"
                value={value}
                onChange={(e) => setValue(e.target.value)}
                autoComplete="new-password"
                aria-invalid={short || undefined}
              />
              <FieldDescription>
                {short
                  ? `${MIN_PASSWORD - value.length} more character${
                      MIN_PASSWORD - value.length === 1 ? "" : "s"
                    } needed.`
                  : `At least ${MIN_PASSWORD} characters.`}
              </FieldDescription>
            </Field>
          </FieldGroup>
          <DialogFooter>
            <DialogClose asChild>
              <Button type="button" variant="outline">
                Cancel
              </Button>
            </DialogClose>
            <Button type="submit" disabled={!canSubmit}>
              Set password
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
