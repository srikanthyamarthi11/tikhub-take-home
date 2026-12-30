import { useState } from "react";
import { BarChart, Bar, XAxis, YAxis, Tooltip, ResponsiveContainer, CartesianGrid } from "recharts";
import { api, money, type SellerDashboard } from "./api";
import { useAsync } from "./useAsync";
import { Banner, Empty, ErrorState, LoadingRows, Money, Panel, Status } from "./ui";

export function SellerView({ userId }: { userId: number }) {
  const { data, loading, error, reload } = useAsync<SellerDashboard>(
    () => api.sellerDashboard(userId),
    [userId],
  );
  const [busy, setBusy] = useState(false);
  const [ok, setOk] = useState<string | null>(null);
  const [failed, setFailed] = useState<string | null>(null);

  async function withdrawAll() {
    if (!data || data.withdrawable_cents <= 0) return;
    setBusy(true); setOk(null); setFailed(null);
    try {
      const w = await api.requestWithdrawal(userId, data.withdrawable_cents);
      setOk(`Withdrawal #${w.id} for ${money(w.amount_cents)} is awaiting admin approval.`);
      reload();
    } catch (err) {
      setFailed(err instanceof Error ? err.message : "Withdrawal failed.");
    } finally {
      setBusy(false);
    }
  }

  if (error) return <ErrorState error={error} onRetry={reload} />;

  const d = data;
  const inDebt = (d?.withdrawable_cents ?? 0) < 0;

  // Gross per day, from this seller's settled orders.
  const byDay = new Map<string, number>();
  for (const o of d?.orders ?? []) {
    if (!o.paid_at) continue;
    const day = o.paid_at.slice(0, 10);
    byDay.set(day, (byDay.get(day) ?? 0) + o.amount_cents);
  }
  const chart = [...byDay.entries()]
    .sort(([a], [b]) => a.localeCompare(b))
    .map(([day, cents]) => ({ day: day.slice(5), gross: cents / 100 }));

  return (
    <>
      <div className="stats">
        <div className="stat">
          <span className="stat-label">Pending settlement</span>
          <span className="stat-value">{loading ? "—" : money(d!.pending_cents)}</span>
          <span className="stat-hint">held 7 days after delivery</span>
        </div>
        <div className="stat">
          <span className="stat-label">Available to withdraw</span>
          <span className={`stat-value${inDebt ? " is-neg" : ""}`}>
            {loading ? "—" : money(d!.withdrawable_cents)}
          </span>
          <span className="stat-hint">
            {inDebt ? "owed back after a refund" : "matured and clear"}
          </span>
        </div>
        <div className="stat">
          <span className="stat-label">Lifetime earnings</span>
          <span className="stat-value">{loading ? "—" : money(d!.lifetime_cents)}</span>
          <span className="stat-hint">your share, net of platform fee</span>
        </div>
      </div>

      <Panel
        title="Withdrawals"
        note={
          inDebt
            ? "A refunded order was clawed back after you had withdrawn it. The balance clears against future sales."
            : undefined
        }
        actions={
          <button
            type="button"
            className="primary"
            onClick={withdrawAll}
            disabled={busy || loading || (d?.withdrawable_cents ?? 0) <= 0}
          >
            {busy ? "Requesting…" : `Withdraw ${money(Math.max(d?.withdrawable_cents ?? 0, 0))}`}
          </button>
        }
      >
        {ok && <Banner tone="ok" onDismiss={() => setOk(null)}>{ok}</Banner>}
        {failed && <Banner tone="bad" onDismiss={() => setFailed(null)}>{failed}</Banner>}

        <table>
          <thead>
            <tr>
              <th>ID</th><th>Amount</th><th>Status</th><th>Requested</th>
            </tr>
          </thead>
          {loading ? (
            <LoadingRows cols={4} rows={2} />
          ) : (
            <tbody>
              {d!.withdrawals.map((w) => (
                <tr key={w.id}>
                  <td className="id">{w.id}</td>
                  <td className="num"><Money cents={w.amount_cents} /></td>
                  <td><Status state={w.state} /></td>
                  <td className="dim">{new Date(w.requested_at).toLocaleString()}</td>
                </tr>
              ))}
            </tbody>
          )}
        </table>
        {!loading && d!.withdrawals.length === 0 && (
          <Empty title="No withdrawals yet" hint="Earnings become available 7 days after delivery." />
        )}
      </Panel>

      <Panel title="Gross sales per day">
        {loading ? (
          <div className="panel-body"><div className="skeleton" style={{ height: 160 }} /></div>
        ) : chart.length === 0 ? (
          <Empty title="No settled sales yet" />
        ) : (
          <div className="panel-body" style={{ height: 200 }}>
            <ResponsiveContainer>
              <BarChart data={chart} margin={{ top: 4, right: 4, bottom: 0, left: -16 }}>
                <CartesianGrid vertical={false} stroke="#edeff2" />
                <XAxis dataKey="day" fontSize={11} tickLine={false} axisLine={{ stroke: "#e3e6ea" }} />
                <YAxis fontSize={11} tickLine={false} axisLine={false} width={48} />
                <Tooltip
                  cursor={{ fill: "#f3f4f6" }}
                  contentStyle={{ fontSize: 12, borderRadius: 6, border: "1px solid #e3e6ea" }}
                  formatter={(v: number) => [`$${v.toFixed(2)}`, "gross"]}
                />
                <Bar dataKey="gross" fill="#1f6feb" maxBarSize={28} radius={[2, 2, 0, 0]} />
              </BarChart>
            </ResponsiveContainer>
          </div>
        )}
      </Panel>

      <Panel title="Orders for your products">
        <table>
          <thead>
            <tr>
              <th>ID</th><th>Product</th><th className="num">Qty</th>
              <th className="num">Gross</th><th>Status</th><th>Settles</th>
            </tr>
          </thead>
          {loading ? (
            <LoadingRows cols={6} />
          ) : (
            <tbody>
              {d!.orders.map((o) => (
                <tr key={o.id}>
                  <td className="id">{o.id}</td>
                  <td className="title">{o.title}</td>
                  <td className="num">{o.quantity}</td>
                  <td className="num"><Money cents={o.amount_cents} /></td>
                  <td><Status state={o.state} /></td>
                  <td className="dim">
                    {o.settles_at ? new Date(o.settles_at).toLocaleDateString() : "—"}
                  </td>
                </tr>
              ))}
            </tbody>
          )}
        </table>
        {!loading && d!.orders.length === 0 && <Empty title="No orders yet" />}
      </Panel>
    </>
  );
}
