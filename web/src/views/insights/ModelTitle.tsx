import { providerColor, tailCode } from "../../lib/palette";
import { ProviderIcon } from "../../components/ui";

/**
 * A model's identity line: the provider mark, the registration mark, and the
 * full id next to it. The line measures its own width (index.css,
 * `.model-title`) and gives up the mark before the id: with room for both it
 * shows both; on a row too narrow for that it shows the id alone, since the
 * id is the one that cannot be shortened; and only where not even the id
 * fits does the mark — the id's distinctive part — carry the row alone.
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
    <span className={`model-title flex items-baseline gap-2 min-w-0${grow ? " flex-1" : ""}`}>
      <span className="!self-center flex items-center">
        <ProviderIcon provider={provider} size={12} color={color} />
      </span>
      <span className="model-title-mark tailcode shrink-0" style={{ color }}>
        {tailCode(model)}
      </span>
      <span className="model-title-id min-w-0 truncate text-label2" title={model}>
        {model}
      </span>
    </span>
  );
}
