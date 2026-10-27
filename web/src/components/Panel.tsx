import type { ReactNode } from "react";
import { cn } from "../lib/cn";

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
    <section className={cn("rounded-lg border border-line bg-bg1", className)}>
      {title && (
        <header className="flex h-12 items-center justify-between border-b border-line px-5">
          <h2 className="text-[13px] font-medium text-hi">{title}</h2>
          {right}
        </header>
      )}
      <div className={cn("p-5", bodyClassName)}>{children}</div>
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
    <header className="mb-8 flex flex-wrap items-end justify-between gap-4">
      <div>
        <h1 className="text-[22px] leading-7 font-semibold tracking-tight text-hi">{title}</h1>
        <p className="mt-1 text-[13px] text-mid">{description}</p>
      </div>
      {actions && <div className="flex items-center gap-2">{actions}</div>}
    </header>
  );
}
