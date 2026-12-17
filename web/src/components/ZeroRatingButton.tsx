import { ReceiptIcon } from "lucide-react";

import type { ServerInfo } from "@/api/types";
import { ConfirmButton } from "@/components/ConfirmButton";
import { Button } from "@/components/ui/button";

/**
 * publicServerWarning is said wherever a server any client can pick is about to be
 * exempted. The tower knows that only while the server is connected.
 */
export function publicServerWarning(server: ServerInfo): string | undefined {
  if (server.connected && !server.allow_ingress) return undefined;
  return server.connected
    ? "Clients choose this server themselves, so any of them could avoid billing by attaching to it. Exempt only servers that do not allow ingress."
    : "This server is offline, so whether it allows ingress is unknown. If it does, any client could avoid billing by attaching to it.";
}

/**
 * ZeroRatingButton exempts one client or server from relay billing, or ends that. Only
 * exempting asks first: it stops charging someone, and billing again is the normal state.
 */
export function ZeroRatingButton({
  subject,
  covers,
  zeroRated,
  warning,
  disabled,
  onChange,
}: {
  /** What is exempted, e.g. "client laptop". */
  subject: string;
  /** Which relayed traffic that covers, to finish "Relayed traffic …". */
  covers: string;
  zeroRated: boolean;
  warning?: string;
  disabled: boolean;
  onChange: (zeroRated: boolean) => void;
}) {
  if (zeroRated) {
    return (
      <Button variant="outline" size="sm" disabled={disabled} onClick={() => onChange(false)}>
        <ReceiptIcon data-icon="inline-start" />
        Bill again
      </Button>
    );
  }
  return (
    <ConfirmButton
      label="Zero-rate"
      icon={<ReceiptIcon data-icon="inline-start" />}
      title={`Zero-rate ${subject}?`}
      description={
        <>
          Relayed traffic {covers} stops counting against the tunnel owner, and keeps working when
          the owner&apos;s quota is used up. It applies to new sessions.
          {warning && <span className="text-down mt-2 block">{warning}</span>}
        </>
      }
      confirmLabel="Zero-rate"
      disabled={disabled}
      onConfirm={() => onChange(true)}
    />
  );
}
