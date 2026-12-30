import { useState } from "react";
import { api, money, type AdminWithdrawal } from "./api";
import { useAsync } from "./useAsync";
import { Banner, Empty, ErrorState, LoadingRows, Money, Panel, Status } from "./ui";

export function AdminView({ userId }: { userId: number }) {
  const { data, loading, error, reload } = useAsync<AdminWithdrawal[]>(
    () => api.adminWithdrawals(userId),
    [userId],
  );
  // Keyed by withdrawal id, so one row's spinner does not disable the others.
  const [busy, setBusy] = useState<number | null>(null);
  const [ok, setOk] = useState<string | null>(null);
  const [failed, setFailed] = useState<string | null>(null);

  async function decide(w: AdminWithdrawal, approve: boolean) {
    setBusy(w.id); setOk(null); setFailed(null);
    try {
      await api.decideWithdrawal(userId, w.id, approve);
      setOk(`Withdrawal #${w.id} for ${money(w.amount_cents)} was ${approve ? "approved" : "rejected"}.`);
      reload();
    } catch (err) {
      // A second decision on the same row returns 409: the guarded transition
      // refused it. Showing the server's wording is the honest thing here.
      setFailed(err instanceof Error ? err.message : "Could not record that decision.");
    } finally {
      setBusy(null);
    }
  }

  if (error) return <ErrorState error={error} onRetry={reload} />;

  const rows = data ?? [];
  const queue = rows.filter((w) => w.state === "requested");
  const settled = rows.filter((w) => w.state !== "requested");
  const queuedCents = queue.reduce((sum, w) => sum + w.amount_cents, 0);

  return (
    <>
      <div className="stats">
        <div className="stat">
          <span className="stat-label">Awaiting decision</span>
          <span className="stat-value">{loading ? "—" : queue.length}</span>
          <span className="stat-hint">{loading ? "" : `${money(queuedCents)} in total`}</span>
        </div>
        <div className="stat">
          <span className="stat-label">Decided</span>
          <span className="stat-value">{loading ? "—" : settled.length}</span>
          <span className="stat-hint">approved or rejected</span>
        </div>
      </div>

      {ok && <Banner tone="ok" onDismiss={() => setOk(null)}>{ok}</Banner>}
      {failed && <Banner tone="bad" onDismiss={() => setFailed(null)}>{failed}</Banner>}

      <Panel
        title="Withdrawal requests"
        note="Approving moves the money out of the seller's withdrawable balance. A request can only be decided once."
        actions={<button type="button" className="link" onClick={reload}>Refresh</button>}
      >
        <table>
          <thead>
            <tr>
              <th>ID</th>
              <th>Seller</th>
              <th className="num">Amount</th>
              <th>Status</th>
              <th>Requested</th>
              <th className="num">Decision</th>
            </tr>
          </thead>
          {loading ? (
            <LoadingRows cols={6} />
          ) : (
            <tbody>
              {rows.map((w) => (
                <tr key={w.id}>
                  <td className="dim">{w.id}</td>
                  <td>{w.seller_email}</td>
                  <td className="num"><Money cents={w.amount_cents} /></td>
                  <td><Status state={w.state} /></td>
                  <td className="dim">{new Date(w.requested_at).toLocaleString()}</td>
                  <td className="num">
                    {w.state === "requested" ? (
                      <span className="row-actions">
                        <button
                          type="button"
                          disabled={busy === w.id}
                          onClick={() => decide(w, true)}
                        >
                          {busy === w.id ? "…" : "Approve"}
                        </button>
                        <button
                          type="button"
                          className="danger"
                          disabled={busy === w.id}
                          onClick={() => decide(w, false)}
                        >
                          Reject
                        </button>
                      </span>
                    ) : (
                      <span className="dim">—</span>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          )}
        </table>
        {!loading && rows.length === 0 && (
          <Empty title="No withdrawal requests" hint="A seller has to request one first." />
        )}
      </Panel>
    </>
  );
}
