import { useCallback, useEffect, useState } from "react";
import { api } from "../api/client";
import type { Account } from "../api/types";
import { Page, PageError, CardSkeleton, LoadError } from "../components/Page";
import { PageHeader } from "../components/Panel";
import { Button } from "../components/Button";
import { EmptyState } from "../components/EmptyState";
import { AccountCard } from "../components/AccountCard";
import { AddAccountWizard } from "../components/AddAccountWizard";
import { useToast } from "../components/Toast";
import { useInterval } from "../lib/hooks";

export default function AccountsPage() {
  const [loadError, setLoadError] = useState<string | null>(null);
  const [accounts, setAccounts] = useState<Account[] | null>(null);
  const [wizardOpen, setWizardOpen] = useState(false);
  const toast = useToast();

  const load = useCallback(
    () =>
      api.accounts
        .list()
        .then((value) => {
          setAccounts(value);
          setLoadError(null);
        })
        .catch((e) => {
          const message =
            e instanceof Error
              ? e.message
              : "Couldn’t load accounts. Try again.";
          // The banner keeps operator copy clean; keep the raw cause in the
          // console for diagnosis.
          console.error("account refresh failed:", message);
          setLoadError(message);
        }),

    [],
  );

  useEffect(() => {
    void load();
  }, [load]);

  // Keep quota readings fresh and make failed refreshes visible.
  useInterval(() => void load(), 15_000);

  if (loadError && !accounts)
    return (
      <PageError
        title="Accounts"
        message={loadError}
        onRetry={() => {
          setLoadError(null);
          void load();
        }}
      />
    );
  if (!accounts)
    return (
      <div className="work-list" aria-busy="true" aria-label="Loading">
        <CardSkeleton />
        <CardSkeleton />
      </div>
    );

  const pauseToggle = async (a: Account) => {
    try {
      if (a.state === "paused") {
        await api.accounts.resume(a.id);
        toast(`${a.label} resumed, requests route to it again`);
      } else {
        await api.accounts.pause(a.id);
        toast(`${a.label} paused`);
      }
    } catch (e) {
      toast(
        e instanceof Error ? e.message : "That didn't work. Try again",
        "err",
      );
    }
    await load();
  };

  const remove = async (a: Account) => {
    try {
      await api.accounts.remove(a.id);
      toast(`${a.label} removed, its credentials stay on disk`);
    } catch (e) {
      toast(
        e instanceof Error
          ? e.message
          : "Could not remove the account. Try again",
        "err",
      );
    }
    await load();
  };

  return (
    <Page>
      <PageHeader
        title="Accounts"
        description="Sign in providers and manage their quota windows."
        actions={
          accounts.length > 0 && (
            <Button variant="primary" onClick={() => setWizardOpen(true)}>
              Add account
            </Button>
          )
        }
      />

      {loadError && (
        <LoadError
          message="Couldn’t refresh account usage; check the connection and retry while the last values stay visible."
          onRetry={() => void load()}
        />
      )}
      {accounts.length === 0 ? (
        <EmptyState
          title="No accounts yet"
          body="Add an account and authorize it in your browser to start serving requests."
          action={
            <Button variant="primary" onClick={() => setWizardOpen(true)}>
              Add account
            </Button>
          }
        />
      ) : (
        <div className="work-list">
          {accounts.map((a) => (
            <AccountCard
              key={a.id}
              account={a}
              onPauseToggle={pauseToggle}
              onRemove={remove}
            />
          ))}
        </div>
      )}

      <AddAccountWizard
        open={wizardOpen}
        onClose={() => setWizardOpen(false)}
        onAdded={(label) => {
          toast(`${label} added`);
          void load();
        }}
      />
    </Page>
  );
}
