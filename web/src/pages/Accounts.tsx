import { useEffect, useState } from "react";
import { AnimatePresence } from "framer-motion";
import { Plus } from "lucide-react";
import { api } from "../api/client";
import type { Account } from "../api/types";
import { Page, PageLoading } from "../components/Page";
import { PageHeader } from "../components/Panel";
import { Button } from "../components/Button";
import { EmptyState } from "../components/EmptyState";
import { AccountCard } from "../components/AccountCard";
import { AddAccountWizard } from "../components/AddAccountWizard";
import { useToast } from "../components/Toast";

export default function AccountsPage() {
  const [accounts, setAccounts] = useState<Account[] | null>(null);
  const [wizardOpen, setWizardOpen] = useState(false);
  const toast = useToast();

  const load = () => api.accounts.list().then(setAccounts);

  useEffect(() => {
    let alive = true;
    api.accounts.list().then((a) => alive && setAccounts(a));
    return () => {
      alive = false;
    };
  }, []);

  if (!accounts) return <PageLoading rows={3} />;

  const pauseToggle = async (a: Account) => {
    if (a.status === "paused") {
      await api.accounts.resume(a.id);
      toast(`${a.label} enabled`);
    } else {
      await api.accounts.pause(a.id);
      toast(`${a.label} paused`);
    }
    void load();
  };

  const remove = async (a: Account) => {
    await api.accounts.remove(a.id);
    toast(`${a.label} removed from the pool`);
    void load();
  };

  return (
    <Page>
      <PageHeader
        title="Accounts"
        description="Every subscription parked in the hangar, with its burn and health."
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
            {accounts.map((a) => (
              <AccountCard key={a.id} account={a} onPauseToggle={pauseToggle} onRemove={remove} />
            ))}
          </AnimatePresence>
        </div>
      )}

      <AddAccountWizard
        open={wizardOpen}
        onClose={() => setWizardOpen(false)}
        onAdded={(a) => {
          toast(`${a.label} parked`);
          void load();
        }}
      />
    </Page>
  );
}
