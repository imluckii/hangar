import type { AccountStatus, QuotaWindow } from "../api/types";
import { StatusDot } from "./Status";
import { WindowCell } from "./charts/WindowBar";

export interface WindowRow {
  id: string;
  label: string;
  status?: AccountStatus;
  fiveHour: QuotaWindow;
  weekly: QuotaWindow;
}

/** Per-account 5-hour and weekly quota windows, used on Dashboard and Usage. */
export function WindowRows({ rows }: { rows: WindowRow[] }) {
  return (
    <div>
      <div className="grid grid-cols-[minmax(130px,190px)_1fr_1fr] gap-x-6 pb-2 text-[11px] text-low">
        <span>Account</span>
        <span>5-hour window</span>
        <span>Weekly window</span>
      </div>
      <div className="flex flex-col divide-y divide-line">
        {rows.map((r, i) => (
          <div
            key={r.id}
            className="grid grid-cols-[minmax(130px,190px)_1fr_1fr] items-center gap-x-6 py-3"
          >
            <div className="flex min-w-0 items-center gap-2">
              {r.status != null && <StatusDot status={r.status} />}
              <span className="truncate text-[13px] text-hi">{r.label}</span>
            </div>
            <WindowCell name="" window={r.fiveHour} delay={i * 0.04} />
            <WindowCell name="" window={r.weekly} delay={i * 0.04 + 0.03} />
          </div>
        ))}
      </div>
    </div>
  );
}
