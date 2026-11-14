import { test } from "node:test";
import assert from "node:assert/strict";
import { accountLimits, nextReset, quotaDrain, quotaPoints } from "../src/lib/quota.ts";
import type { Account, QuotaAccount, QuotaPoint } from "../src/api/types.ts";

const t = (hour: number) => new Date(Date.UTC(2026, 10, 14, hour)).toISOString();
test("history restores limits after restart without replacing a fresher live capture", () => {
  const hist: QuotaAccount = { accountId: "one", t: t(1), primaryUsed: 30, primaryResetsS: 3600, secondaryUsed: -1, secondaryResetsS: 0 };
  const account = { limits: null } as Account;
  assert.equal(accountLimits(account, hist)?.primary?.percentUsed, 30);
  assert.equal(accountLimits(account, hist)?.secondary, null);
  account.limits = { capturedAt: t(2), primary: { percentUsed: 40, windowSeconds: 18000, resetsInSeconds: 3600 }, secondary: null };
  assert.equal(accountLimits(account, hist), account.limits);
  assert.equal(nextReset([account.limits], Date.parse(t(2))), Date.parse(t(3)));
  assert.equal(nextReset([account.limits], Date.parse(t(4))), null);
});
test("duplicate captures and capacity changes don't fabricate drain", () => {
  const p = (hour: number, remainingPct: number, totalPct: number): QuotaPoint => ({ t: t(hour), remainingPct, totalPct, drainPerHour: null });
  const points = quotaPoints([p(0, 90, 100), p(1, 80, 100), p(1, 170, 200), p(2, 150, 200), p(3, 0, 0)]);
  assert.equal(points.length, 3);
  assert.deepEqual(quotaDrain(points), [{ t: t(2), v: 20 }]);
  assert.deepEqual(quotaPoints([]), []);
});
