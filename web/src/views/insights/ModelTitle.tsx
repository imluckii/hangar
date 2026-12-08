import { providerColor } from "../../lib/palette";
import { providerName } from "../../lib/insights";
import { Mark } from "../../components/ui";

/**
 * A model's identity line: the provider's mark and the model id exactly as
 * the engine reports it. The id is an identifier, so it is never reworded
 * or shortened: it carries its family in every layout
 * ("deepseek-v4.1-flash", never "4.1 FLASH") and wraps rather than being
 * cut. Nothing here merges two rows: the same model name on two providers
 * is two paths, each with its own figures.
 */
export function ModelTitle({ model, provider }: { model: string; provider: string }) {
  return (
    <span className="ins-model">
      <Mark color={providerColor(provider)} />
      <span className="ins-model-id">{model}</span>
    </span>
  );
}

/**
 * The provider's name as text. A dot alone is not a label: with the name
 * printed, the same model on two providers reads as two rows even when the
 * two dots look alike. An empty provider reads as unknown, never as a blank.
 */
export function ProviderName({ id }: { id: string }) {
  return <span className="ins-provider">{providerName(id)}</span>;
}
