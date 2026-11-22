import { useEffect, useRef, useState } from "react";

/**
 * Custom dropdown, no native select — the portal's `.dd` pattern: mono face,
 * rotating caret, a quiet card menu with a lamp-green dot on the selected
 * item and right-aligned notes. Closes on outside press and Escape.
 */
export interface DropItem {
  value: string;
  label: string;
  note?: string;
}

export function Dropdown({
  items,
  value,
  onChange,
  ariaLabel,
  disabled,
}: {
  items: DropItem[];
  value: string;
  onChange: (v: string) => void;
  ariaLabel: string;
  disabled?: boolean;
}) {
  const [open, setOpen] = useState(false);
  const rootRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (!open) return;
    const away = (e: PointerEvent) => {
      if (rootRef.current && !rootRef.current.contains(e.target as Node)) setOpen(false);
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        setOpen(false);
        rootRef.current?.querySelector<HTMLButtonElement>(".dd-btn")?.focus();
      }
    };
    document.addEventListener("pointerdown", away);
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("pointerdown", away);
      document.removeEventListener("keydown", onKey);
    };
  }, [open]);

  const menuRef = useRef<HTMLDivElement>(null);
  const rove = (dir: 1 | -1) => {
    const els = [...(menuRef.current?.querySelectorAll<HTMLButtonElement>(".dd-item") ?? [])];
    if (els.length === 0) return;
    const i = els.indexOf(document.activeElement as HTMLButtonElement);
    els[Math.min(els.length - 1, Math.max(0, i < 0 ? 0 : i + dir))].focus();
  };

  const current = items.find((i) => i.value === value);

  return (
    <div ref={rootRef} className={`dd${open ? " open" : ""}`}>
      <button
        type="button"
        className="dd-btn"
        aria-haspopup="listbox"
        aria-expanded={open}
        aria-label={ariaLabel}
        disabled={disabled}
        onClick={() => setOpen((v) => !v)}
        onKeyDown={(e) => {
          if (e.key === "ArrowDown" && open) {
            e.preventDefault();
            rove(1);
          }
        }}
      >
        <span>{current?.label ?? value}</span>
        <svg className="dd-caret" width="9" height="9" viewBox="0 0 10 10" fill="none" aria-hidden="true">
          <path d="M2 3.5 5 6.5 8 3.5" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round" />
        </svg>
      </button>
      <div ref={menuRef} className="dd-menu" role="listbox" aria-label={ariaLabel} onKeyDown={(e) => {
        if (e.key === "ArrowDown") {
          e.preventDefault();
          rove(1);
        } else if (e.key === "ArrowUp") {
          e.preventDefault();
          rove(-1);
        }
      }}>
        {items.map((it) => (
          <button
            key={it.value}
            type="button"
            role="option"
            aria-selected={it.value === value}
            className="dd-item"
            onClick={() => {
              onChange(it.value);
              setOpen(false);
            }}
          >
            <span className="dot" aria-hidden="true" />
            <span className="lbl">{it.label}</span>
            {it.note && <span className="n">{it.note}</span>}
          </button>
        ))}
      </div>
    </div>
  );
}
