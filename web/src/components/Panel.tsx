import type { ReactNode } from "react";
import { cn } from "../lib/cn";

/**
 * The one card. Skin lives in `.card` (index.css); walls are 16px on
 * phones and 20px from md. A titled card keeps its title block exactly
 * 12px above the body — never a dead gap.
 */
export function Panel({
  title,
  right,
  children,
  className,
  bodyClassName,
}: {
  title?: string;
  right?: ReactNode;
  children: ReactNode;
  className?: string;
  bodyClassName?: string;
}) {
  return (
    <section className={cn("card", className)}>
      {title && (
        <header className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2 px-4 pt-4 md:px-5 md:pt-5">
          <h2 className="text-body font-medium text-hi">{title}</h2>
          {right}
        </header>
      )}
      <div
        className={cn(
          "px-4 pb-4 md:px-5 md:pb-5",
          title ? "pt-3" : "pt-4 md:pt-5",
          bodyClassName,
        )}
      >
        {children}
      </div>
    </section>
  );
}

export function PageHeader({
  title,
  description,
  actions,
}: {
  title: string;
  description: string;
  actions?: ReactNode;
}) {
  return (
    <header className="mb-6 flex flex-wrap items-end justify-between gap-4">
      {/* flex-1 keeps the basis at zero: a long description can't push a
          lone action onto its own wrapped row on phones */}
      <div className="min-w-0 basis-full sm:basis-auto sm:flex-1">
        <h1 className="text-title leading-tight font-medium tracking-tight text-hi">
          {title}
        </h1>
        <p className="mt-2 max-w-prose text-small leading-6 text-mid">
          {description}
        </p>
      </div>
      {actions && (
        <div className="flex shrink-0 items-center gap-2">{actions}</div>
      )}
    </header>
  );
}
