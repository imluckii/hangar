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
    <div className="flex flex-col items-center justify-center rounded-lg border border-dashed border-line2 px-6 py-16 text-center">
      <p className="text-[14px] font-medium text-hi">{title}</p>
      <p className="mt-1 max-w-sm text-[13px] leading-5 text-mid">{body}</p>
      {action && <div className="mt-5">{action}</div>}
    </div>
  );
}
