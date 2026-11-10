import type { ReactNode } from "react";

export function EmptyState({
  title,
  body,
  action,
}: {
  title: string;
  body: string;
  action?: ReactNode;
}) {
  return (
    <div className="rounded-lg bg-bg1 p-4 text-left md:p-5">
      <p className="text-body font-medium text-hi">{title}</p>
      <p className="mt-2 max-w-prose text-small leading-5 text-mid">{body}</p>
      {action && <div className="mt-4">{action}</div>}
    </div>
  );
}
