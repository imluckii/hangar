import { useCallback, useEffect, useState } from "react";
import { AnimatePresence } from "framer-motion";
import { Plus } from "lucide-react";
import { api } from "../api/client";
import type { Account } from "../api/types";
import { Page, CardSkeleton } from "../components/Page";
import { PageHeader } from "../components/Panel";
import { Button } from "../components/Button";
import { EmptyState } from "../components/EmptyState";
import { AccountCard } from "../components/AccountCard";
import { AddAccountWizard } from "../components/AddAccountWizard";
import { useToast } from "../components/Toast";
import { useInterval } from "../lib/hooks";

export default function AccountsPage() {
  const [accounts, setAccounts] = useState<Account[] | null>(null);
  const [wizardOpen, setWizardOpen] = useState(false);
  const toast = useToast();

  const load = useCallback(
    () =>
      api.accounts
        .list()
        .then(setAccounts)
        .catch((e) => toast(e instanceof Error ? e.message : "Could not load accounts", "err")),
    [toast],
  );

  useEffect(() => {
    void load();
  }, [load]);

  // Quiet refresh so newly captured usage windows and limit bars show up
  // without a manual reload; background failures stay silent.
  useInterval(() => {
    api.accounts.list().then(setAccounts).catch(() => {});
  }, 15_000);

  if (!accounts)
    return (
      <div className="grid grid-cols-1 gap-4 lg:grid-cols-2" aria-busy="true" aria-label="Loading">
        <CardSkeleton />
        <CardSkeleton />
      </div>
    );

  const pauseToggle = async (a: Account) => {
    try {
      if (a.state === "paused") {
        await api.accounts.resume(a.id);
        toast(`${a.label} enabled`);
      } else {
        await api.accounts.pause(a.id);
        toast(`${a.label} paused`);
      }
    } catch (e) {
      toast(e instanceof Error ? e.message : "Action failed", "err");
    }
    void load();
  };

  const remove = async (a: Account) => {
    try {
      await api.accounts.remove(a.id);
      toast(`${a.label} removed — its credentials stay on disk`);
    } catch (e) {
      toast(e instanceof Error ? e.message : "Remove failed", "err");
    }
    void load();
  };

  return (
    <Page>
      <PageHeader
        title="Accounts"
        description="Every subscription parked in the hangar, with its live state and 24h burn."
        actions={
          <Button variant="primary" onClick={() => setWizardOpen(true)}>
            <Plus size={14} /> Add account
          </Button>
        }
      />

      {accounts.length === 0 ? (
        <EmptyState
          title="No accounts parked yet"
          body="Add your first Codex or Claude account — logins run through the provider's own device flow."
          action={
            <Button variant="primary" onClick={() => setWizardOpen(true)}>
              <Plus size={14} /> Add account
            </Button>
          }
        />
      ) : (
        <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
          <AnimatePresence initial={false}>
            {accounts.map((a, i) => (
              <AccountCard
                key={a.id}
                account={a}
                index={i}
                onPauseToggle={pauseToggle}
                onRemove={remove}
              />
            ))}
          </AnimatePresence>
        </div>
      )}

      <AddAccountWizard
        open={wizardOpen}
        onClose={() => setWizardOpen(false)}
        onAdded={(label) => {
          toast(`${label} parked`);
          void load();
        }}
      />
    </Page>
  );
}
