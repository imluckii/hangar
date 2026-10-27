import { cn } from "../lib/cn";
import type { AccountStatus, Provider } from "../api/types";

export const STATUS_COLOR: Record<AccountStatus, string> = {
  up: "bg-ok",
  paused: "bg-low",
  cooldown: "bg-warn",
  error: "bg-err",
};

export const STATUS_LABEL: Record<AccountStatus, string> = {
  up: "Up",
  paused: "Paused",
  cooldown: "Cooldown",
  error: "Error",
};

export function StatusDot({
  status,
  className,
}: {
  status: AccountStatus;
  className?: string;
}) {
  return (
    <span
      className={cn("inline-block size-1.5 shrink-0 rounded-full", STATUS_COLOR[status], className)}
      title={STATUS_LABEL[status]}
    />
  );
}

export function StatusPill({ status }: { status: AccountStatus }) {
  return (
    <span className="inline-flex items-center gap-1.5 text-[12px] text-mid">
      <StatusDot status={status} />
      {STATUS_LABEL[status]}
    </span>
  );
}

export const PROVIDER_COLOR: Record<Provider, string> = {
  codex: "bg-codex",
  claude: "bg-claude",
  gemini: "bg-gemini",
};

export function ProviderDot({ provider }: { provider: Provider }) {
  return (
    <span
      className={cn("inline-block size-1.5 shrink-0 rounded-full", PROVIDER_COLOR[provider])}
      aria-hidden
    />
  );
}

export function ProviderTag({ provider }: { provider: Provider }) {
  return (
    <span className="inline-flex items-center gap-1.5 text-[12px] text-mid">
      <span className={cn("inline-block size-1.5 rounded-full", PROVIDER_COLOR[provider])} />
      {provider === "codex" ? "Codex" : provider === "claude" ? "Claude" : "Gemini"}
    </span>
  );
}
