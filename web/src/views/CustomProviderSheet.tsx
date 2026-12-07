/**
 * The Custom provider step of the Add account sheet: one form that records
 * an OpenAI-compatible upstream and its first account in a single save.
 *
 * It renders inside the Add account sheet, so there is never more than one
 * sheet on screen; the sheet's footer submits it through CUSTOM_FORM_ID.
 * Nothing is written until the engine has checked the address and the key
 * against the provider's own catalog, so a refusal always leaves the form
 * open with the reason beside what to change. The key lives only in this
 * component's state: it is sent once and dropped on save or on close.
 */
import { useEffect, useRef, useState, type FormEvent, type ReactNode } from "react";
import { ApiError, api } from "../api/client";
import type { CustomProviderCreated } from "../api/types";
import { Glyph, Segmented } from "../components/ui";

/** The <form> the footer's submit button belongs to. */
export const CUSTOM_FORM_ID = "custom-provider-form";

type Field = "label" | "id" | "base_url" | "api_key";
type Errors = Partial<Record<Field, string>>;

/** What went up, without the key. */
export interface CustomProviderSent {
  id: string;
  label: string;
  base_url: string;
  /** host, with its port when it has one. */
  host: string;
  auth: "bearer" | "x-api-key";
  models: string[];
}

/** The engine's ID rule: lowercase, digits and dashes, a letter or digit at
 *  each end, 40 characters at most. */
const ID_RE = /^[a-z0-9](?:[a-z0-9-]{0,38}[a-z0-9])?$/;
const ID_MAX = 40;
/** Ids the engine keeps for itself: the built-ins and a few reserved words. */
const RESERVED_IDS = ["codex", "claude", "grok", "opencode-go", "zai", "cursor", "custom", "other", "opencode", "openai", "anthropic"];
/** The limit is in Unicode characters, not UTF-16 units. */
const LABEL_MAX = 80;

/** A name as a provider id: "Acme Lab (EU)" -> "acme-lab-eu". Empty when the
 *  name has nothing an id can use. */
function suggestProviderId(name: string): string {
  return slugify(name)
    .replace(/-{2,}/g, "-")
    .replace(/^-+|-+$/g, "")
    .slice(0, ID_MAX)
    .replace(/-+$/g, "");
}

/** What the ID field accepts as it is typed. The rule itself (a letter or
 *  digit at each end) is checked on save, so a dash can sit at an end while
 *  the id is being written. */
function cleanProviderId(raw: string): string {
  return slugify(raw).slice(0, ID_MAX);
}

function slugify(raw: string): string {
  return raw
    .toLowerCase()
    .replace(/[\s_]+/g, "-")
    .replace(/[^a-z0-9-]/g, "");
}

/** One model id per line (a pasted comma-separated list reads the same);
 *  blank lines are nothing, and an id is listed once. */
function parseModelIds(text: string): string[] {
  const out: string[] = [];
  for (const part of text.split(/[\n,]+/)) {
    const id = part.trim();
    if (id && !out.includes(id)) out.push(id);
  }
  return out;
}

function isPrivateHost(host: string): boolean {
  const h = host.toLowerCase().replace(/\.$/, "");
  if (h === "localhost" || h.endsWith(".localhost") || h.endsWith(".local") || h.endsWith(".internal")) return true;
  const v4 = /^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/.exec(h);
  if (v4) {
    const a = Number(v4[1]);
    const b = Number(v4[2]);
    return (
      a === 0 ||
      a === 10 ||
      a === 127 ||
      (a === 169 && b === 254) ||
      (a === 172 && b >= 16 && b <= 31) ||
      (a === 192 && b === 168) ||
      (a === 100 && b >= 64 && b <= 127) ||
      a >= 224
    );
  }
  // IPv6, as a URL spells it: [::1], [fc12::1], [fe80::1]
  const v6 = /^\[([0-9a-f:.]+)\]$/i.exec(h)?.[1];
  if (v6) return v6 === "::1" || /^f[cd][0-9a-f]{2}:/i.test(v6) || /^fe[89ab][0-9a-f]:/i.test(v6);
  return h === "::1";
}

type BaseUrl = { ok: true; href: string; host: string } | { ok: false; error: string };

/** The address rule the panel can check before the engine does: a full
 *  https address, with nothing but a path in it, on a public host. The
 *  engine's own check (which resolves the name) is the one that counts. */
function parseBaseUrl(raw: string): BaseUrl {
  const text = raw.trim();
  if (!text) return { ok: false, error: "Enter the provider's base URL" };
  let url: URL;
  try {
    url = new URL(text);
  } catch {
    return { ok: false, error: "Enter a full address, like https://api.example.com/v1" };
  }
  if (url.protocol !== "https:") return { ok: false, error: "Use an https:// address" };
  if (url.username || url.password) return { ok: false, error: "Take the user name and password out of the address" };
  if (url.search || url.hash) return { ok: false, error: "The address cannot contain \"?\" or \"#\"" };
  if (!url.hostname) return { ok: false, error: "Enter a full address, like https://api.example.com/v1" };
  if (isPrivateHost(url.hostname)) {
    return {
      ok: false,
      error: "The address has to be on the public internet. A private one can only be added by hand in the config file",
    };
  }
  // the base is the full API prefix, with one trailing slash dropped
  return { ok: true, href: `${url.origin}${url.pathname.replace(/\/+$/, "")}`, host: url.host };
}

/** Every rule the form can check itself. */
function validate(draft: { label: string; id: string; base_url: string; api_key: string }, takenIds: readonly string[]): Errors {
  const errors: Errors = {};
  const label = draft.label.trim();
  if (!label) errors.label = "Enter a name";
  else if ([...label].length > LABEL_MAX) errors.label = `Keep the name to ${LABEL_MAX} characters or fewer`;
  if (!draft.id) errors.id = "Enter a provider ID";
  else if (!ID_RE.test(draft.id)) errors.id = "Use lowercase letters, numbers and dashes, starting and ending with a letter or number";
  else if (RESERVED_IDS.includes(draft.id)) errors.id = `"${draft.id}" is reserved. Choose another ID`;
  else if (takenIds.includes(draft.id)) errors.id = "A provider with this ID already exists. Choose another";
  const base = parseBaseUrl(draft.base_url);
  if (!base.ok) errors.base_url = base.error;
  if (!draft.api_key.trim()) errors.api_key = "Paste the provider's API key";
  return errors;
}

/** The fields in the order they are read: the first with an error takes the focus. */
const ORDER: Field[] = ["label", "id", "base_url", "api_key"];

/** A refusal from the engine: its own words (already sanitized there), on
 *  the field they are about when they name one. */
function describeFailure(err: unknown): { field?: Field; message: string; openAdvanced?: boolean } {
  if (!(err instanceof ApiError)) return { message: "Could not reach the engine. Try again" };
  const message = err.message.trim();
  if (err.status === 409) return { field: "id", message: message || "A provider or account with this ID already exists. Choose another ID" };
  if (err.status === 400) {
    const named = /^\s*(label|name|id|base_url|url|api_key|key|auth|models)\b/i.exec(message)?.[1].toLowerCase();
    if (named === "label" || named === "name") return { field: "label", message };
    if (named === "id") return { field: "id", message };
    if (named === "base_url" || named === "url") return { field: "base_url", message };
    if (named === "api_key" || named === "key") return { field: "api_key", message };
    if (named === "auth" || named === "models") return { message, openAdvanced: true };
  }
  if (err.status === 422) {
    // the provider's answer to the address and the key: the engine's reason
    // says which of them it was
    return { message: message || "The provider did not accept this URL and key. Check both and try again" };
  }
  if (err.status === 0) return { message: message || "The engine did not answer. Try again" };
  return { message: message || "The provider could not be saved. Try again" };
}

/** A labeled field with its one hint, or its error in the hint's place. */
function FormField({
  id,
  label,
  error,
  hint,
  children,
}: {
  id: string;
  label: string;
  error?: string;
  hint?: ReactNode;
  children: ReactNode;
}) {
  return (
    <div className="flex flex-col gap-1">
      <label htmlFor={id} className="text-footnote text-ink-2">
        {label}
      </label>
      {children}
      {error ? (
        <p id={`${id}-error`} className="text-footnote text-bad-ink" role="alert">
          {error}
        </p>
      ) : hint ? (
        <p className="text-caption text-ink-3">{hint}</p>
      ) : null}
    </div>
  );
}

const fieldId = (name: string) => `${CUSTOM_FORM_ID}-${name}`;

export function CustomProviderStep({
  takenIds,
  onAdded,
  onBusy,
}: {
  /** Every provider id the engine already lists: a clash is caught here,
   *  before the round trip. */
  takenIds: readonly string[];
  /** Saved. The reply is the engine's 201; the draft is what was sent. */
  onAdded: (reply: CustomProviderCreated, sent: CustomProviderSent) => void;
  /** The sheet stays put while the save is in flight. */
  onBusy?: (busy: boolean) => void;
}) {
  const [label, setLabel] = useState("");
  const [id, setId] = useState("");
  // the id follows the name until it is edited; then it is the operator's
  const [idEdited, setIdEdited] = useState(false);
  const [baseUrl, setBaseUrl] = useState("");
  const [key, setKey] = useState("");
  const [auth, setAuth] = useState<"bearer" | "x-api-key">("bearer");
  const [models, setModels] = useState("");
  const [advanced, setAdvanced] = useState(false);
  const [errors, setErrors] = useState<Errors>({});
  const [formError, setFormError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  /** The four fields, by name: where the focus goes after a refusal. */
  const fields = useRef<Partial<Record<Field, HTMLInputElement | null>>>({});
  const setField = (field: Field) => (el: HTMLInputElement | null) => {
    fields.current[field] = el;
  };
  const formErrorRef = useRef<HTMLParagraphElement>(null);

  const busyRef = useRef(onBusy);
  useEffect(() => {
    busyRef.current = onBusy;
  });
  /** Where the focus must go after a refusal. It waits for the save to end:
   *  a field is disabled while the form is busy, and a disabled field cannot
   *  take the focus. */
  const pendingFocus = useRef<{ field?: Field } | null>(null);
  useEffect(() => {
    const want = pendingFocus.current;
    if (!want || busy) return;
    pendingFocus.current = null;
    if (want.field) fields.current[want.field]?.focus();
    else formErrorRef.current?.focus();
  }, [busy, errors, formError]);
  useEffect(() => {
    busyRef.current?.(busy);
  }, [busy]);

  // The sheet takes the focus when it opens; a moment later the name has
  // it, unless something in the form already does (a step swap focuses the
  // field as it mounts).
  useEffect(() => {
    const timer = window.setTimeout(() => {
      const name = fields.current.label;
      if (name && !name.form?.contains(document.activeElement)) name.focus({ preventScroll: true });
    }, 0);
    return () => window.clearTimeout(timer);
  }, []);

  const suggested = suggestProviderId(label);
  const providerId = idEdited ? id : suggested;

  /** A field's new value: its own error and the form's go with the edit. */
  const edit = (field: Field, set: (v: string) => void) => (v: string) => {
    set(v);
    setFormError(null);
    setErrors((prev) => (prev[field] ? { ...prev, [field]: undefined } : prev));
  };

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (busy) return;
    const base = parseBaseUrl(baseUrl);
    const draft = { label, id: providerId, base_url: base.ok ? base.href : baseUrl, api_key: key };
    const found = validate(draft, takenIds);
    const first = ORDER.find((f) => found[f]);
    if (first) {
      pendingFocus.current = { field: first };
      setErrors(found);
      setFormError(null);
      return;
    }
    setErrors({});
    const modelIds = parseModelIds(models);
    const sent: CustomProviderSent = {
      id: draft.id,
      label: draft.label.trim(),
      base_url: base.ok ? base.href : baseUrl.trim(),
      host: base.ok ? base.host : "",
      auth,
      models: modelIds,
    };
    setBusy(true);
    try {
      const reply = await api.createCustomProvider({
        id: sent.id,
        label: sent.label,
        base_url: sent.base_url,
        api_key: key.trim(),
        auth,
        ...(modelIds.length > 0 ? { models: modelIds } : {}),
      });
      setKey("");
      onAdded(reply, sent);
    } catch (err) {
      // the form stays open, and the key with it (still masked), so a retry
      // after a corrected address does not need it pasted again
      const failure = describeFailure(err);
      if (failure.field) {
        pendingFocus.current = { field: failure.field };
        setErrors({ [failure.field]: failure.message });
        setFormError(null);
      } else {
        pendingFocus.current = {};
        if (failure.openAdvanced) setAdvanced(true);
        setFormError(failure.message);
      }
    } finally {
      setBusy(false);
    }
  };

  const describedBy = (field: Field, name: string) => (errors[field] ? fieldId(`${name}-error`) : undefined);
  const invalid = (field: Field) => (errors[field] ? true : undefined);

  return (
    <form id={CUSTOM_FORM_ID} onSubmit={(e) => void submit(e)} noValidate className="flex flex-col gap-4">
      <FormField id={fieldId("label")} label="Name" error={errors.label}>
        <input
          ref={setField("label")}
          id={fieldId("label")}
          type="text"
          value={label}
          onChange={(e) => edit("label", setLabel)(e.target.value)}
          placeholder="Example Gateway"
          autoComplete="off"
          autoCapitalize="off"
          spellCheck={false}
          maxLength={LABEL_MAX * 2}
          disabled={busy}
          aria-invalid={invalid("label")}
          aria-describedby={describedBy("label", "label")}
          className={`field w-full${errors.label ? " field--bad" : ""}`}
        />
      </FormField>

      <FormField
        id={fieldId("id")}
        label="Provider ID"
        error={errors.id}
        hint={idEdited || !suggested ? "Lowercase letters, numbers and dashes" : "Suggested from the name. You can change it"}
      >
        <input
          ref={setField("id")}
          id={fieldId("id")}
          type="text"
          value={providerId}
          onChange={(e) => {
            setIdEdited(true);
            edit("id", setId)(cleanProviderId(e.target.value));
          }}
          placeholder="example-gateway"
          autoComplete="off"
          autoCapitalize="none"
          spellCheck={false}
          maxLength={ID_MAX}
          disabled={busy}
          aria-invalid={invalid("id")}
          aria-describedby={describedBy("id", "id")}
          className={`field w-full mono${errors.id ? " field--bad" : ""}`}
        />
      </FormField>

      <FormField id={fieldId("url")} label="Base URL" error={errors.base_url} hint="The full API path, up to and including its version part">
        <input
          ref={setField("base_url")}
          id={fieldId("url")}
          type="text"
          inputMode="url"
          value={baseUrl}
          onChange={(e) => edit("base_url", setBaseUrl)(e.target.value)}
          placeholder="https://api.example.com/v1"
          autoComplete="off"
          autoCapitalize="none"
          spellCheck={false}
          disabled={busy}
          aria-invalid={invalid("base_url")}
          aria-describedby={describedBy("base_url", "url")}
          className={`field w-full mono${errors.base_url ? " field--bad" : ""}`}
        />
      </FormField>

      <FormField id={fieldId("key")} label="API key" error={errors.api_key} hint="Stored once. It is never shown again">
        <input
          ref={setField("api_key")}
          id={fieldId("key")}
          type="password"
          value={key}
          onChange={(e) => edit("api_key", setKey)(e.target.value)}
          placeholder="Paste the key"
          autoComplete="off"
          autoCapitalize="none"
          spellCheck={false}
          disabled={busy}
          aria-invalid={invalid("api_key")}
          aria-describedby={describedBy("api_key", "key")}
          className={`field w-full${errors.api_key ? " field--bad" : ""}`}
        />
      </FormField>

      <button
        type="button"
        className="disclosure"
        aria-expanded={advanced}
        aria-controls={advanced ? fieldId("advanced") : undefined}
        onClick={() => setAdvanced((v) => !v)}
      >
        <Glyph name="chevron" />
        <span>Authentication and models</span>
      </button>
      {advanced && (
        <div id={fieldId("advanced")} className="flex flex-col gap-4">
          <div className="flex flex-col gap-1">
            <span className="text-footnote text-ink-2">Authentication</span>
            {/* the full width of the form, the two options even. (The
                segment's own height is the house control's: web/src/index.css
                .seg under a coarse pointer.) */}
            <div className="[&>.seg]:w-full [&>.seg>button]:flex-1">
              <Segmented
                ariaLabel="Authentication"
                options={[
                  { value: "bearer", label: "Bearer" },
                  { value: "x-api-key", label: "X-API-Key" },
                ]}
                value={auth}
                onChange={setAuth}
              />
            </div>
          </div>
          <FormField
            id={fieldId("models")}
            label="Model IDs"
            hint="One per line. Leave empty to use every model the provider lists"
          >
            <textarea
              id={fieldId("models")}
              value={models}
              onChange={(e) => {
                setModels(e.target.value);
                setFormError(null);
              }}
              placeholder={"model-one\nmodel-two"}
              rows={3}
              spellCheck={false}
              disabled={busy}
              className="field w-full mono"
            />
          </FormField>
        </div>
      )}

      {formError && (
        <p ref={formErrorRef} tabIndex={-1} role="alert" className="notice text-bad-ink">
          <Glyph name="alert" />
          {formError}
        </p>
      )}
    </form>
  );
}

/** The sheet footer's one action: it submits the form wherever the footer
 *  sits relative to it. */
export function CustomProviderSubmit({ busy }: { busy: boolean }) {
  return (
    <button type="submit" form={CUSTOM_FORM_ID} className="btn btn-primary btn-full" disabled={busy}>
      {busy ? "Adding…" : "Add provider"}
    </button>
  );
}
