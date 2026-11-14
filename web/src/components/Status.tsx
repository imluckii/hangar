import { cn } from "../lib/cn";
import type { AccountState, Provider } from "../api/types";

const STATE_COLOR: Record<AccountState, string> = {
  active: "bg-ok",
  paused: "bg-low",
  cooldown: "bg-warn",
  error: "bg-err",
};

export const STATE_LABEL: Record<AccountState, string> = {
  active: "Active",
  paused: "Paused",
  cooldown: "Cooldown",
  error: "Error",
};

function StatusDot({
  status,
  className,
}: {
  status: AccountState;
  className?: string;
}) {
  return (
    <span
      className={cn(
        "inline-block size-1.5 shrink-0 rounded-full",
        STATE_COLOR[status],
        className,
      )}
      title={STATE_LABEL[status]}
    />
  );
}

export function StatusPill({ status }: { status: AccountState }) {
  return (
    <span className="inline-flex items-center gap-2 text-caption text-mid">
      <StatusDot status={status} />
      {STATE_LABEL[status]}
    </span>
  );
}

const PROVIDER_COLOR: Record<Provider, string> = {
  codex: "bg-codex",
  claude: "bg-claude",
  grok: "bg-grok",
  "opencode-go": "bg-opencode",
  zai: "bg-zai",
};

const PROVIDER_LABEL: Record<Provider, string> = {
  codex: "Codex",
  claude: "Claude",
  grok: "Grok",
  "opencode-go": "OpenCode Go",
  zai: "Z.AI",
};

export function ProviderDot({ provider }: { provider: Provider }) {
  return (
    <span
      className={cn(
        "inline-block size-1.5 shrink-0 rounded-full",
        PROVIDER_COLOR[provider],
      )}
      aria-hidden
    />
  );
}

export function ProviderTag({ provider }: { provider: Provider }) {
  return (
    <span className="text-caption text-mid">{PROVIDER_LABEL[provider]}</span>
  );
}
