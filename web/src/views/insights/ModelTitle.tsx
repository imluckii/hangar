import { providerColor, tailCode } from "../../lib/palette";
import { ProviderIcon } from "../../components/ui";

/**
 * A model's identity line: the provider mark and the full id. The line
 * measures the room it actually has (index.css, `.model-title`); only where
 * not even the id fits does the tail code — the id's distinctive part —
 * carry the row alone, so an id is shown whole or not at all, never as a
 * stub of a few letters.
 */
export function ModelTitle({
  model,
  provider,
  grow = false,
}: {
  model: string;
  provider: string;
  /** Take the row's spare width (inside a .row, before right-hand figures). */
  grow?: boolean;
}) {
  const color = providerColor(provider);
  return (
    <span className={`model-title flex items-baseline gap-2 min-w-0${grow ? " flex-1" : ""}`} title={model}>
      <span className="self-center flex items-center">
        <ProviderIcon provider={provider} size={12} color={color} />
      </span>
      <span className="model-title-mark tail" style={{ color }}>
        {tailCode(model)}
      </span>
      <span className="model-title-id min-w-0 truncate text-ink">{model}</span>
    </span>
  );
}
