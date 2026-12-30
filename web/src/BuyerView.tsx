import { useState } from "react";
import { api, money, type Order, type Product } from "./api";
import { useAsync } from "./useAsync";
import { Banner, Empty, ErrorState, LoadingRows, Money, Panel, Status } from "./ui";

export function BuyerView({ userId }: { userId: number }) {
  const products = useAsync<Product[]>(() => api.products(userId), [userId]);
  const orders = useAsync<Order[]>(() => api.myOrders(userId), [userId]);
  const [busyId, setBusyId] = useState<number | null>(null);
  const [ok, setOk] = useState<string | null>(null);
  const [failed, setFailed] = useState<string | null>(null);
  const [secrets, setSecrets] = useState<Record<number, string[]>>({});

  async function buy(p: Product) {
    setBusyId(p.id); setOk(null); setFailed(null);
    try {
      const o = await api.createOrder(userId, p.id, 1);
      setOk(`Order #${o.id} placed for ${money(o.amount_cents)}. Stock is held for 15 minutes.`);
      products.reload();
      orders.reload();
    } catch (err) {
      // 409 here is the out-of-stock path: normal in a flash sale, not a fault.
      setFailed(err instanceof Error ? err.message : "Could not place the order.");
    } finally {
      setBusyId(null);
    }
  }

  // Checkout. The provider answers immediately but delivers its callback later,
  // so the order does not become "delivered" on this click -- it becomes
  // delivered when our server has processed what the provider sends back.
  async function pay(o: Order) {
    setBusyId(-o.id); setOk(null); setFailed(null);
    try {
      await api.pay(o.id, o.amount_cents);
      setOk(`Paid ${money(o.amount_cents)} for order #${o.id}. The provider will call back shortly — this list refreshes on its own.`);
      pollUntilSettled(o.id);
    } catch (err) {
      setFailed(err instanceof Error ? err.message : "The payment provider could not be reached.");
    } finally {
      setBusyId(null);
    }
  }

  // The callback is deliberately delayed and sometimes fails, so poll briefly
  // rather than asking the person to hit refresh.
  function pollUntilSettled(orderId: number) {
    let tries = 0;
    const timer = setInterval(async () => {
      tries += 1;
      const fresh = await api.myOrders(userId).catch(() => null);
      const found = fresh?.find((x) => x.id === orderId);
      if (found && found.state !== "pending_payment") {
        orders.reload();
        clearInterval(timer);
        return;
      }
      orders.reload();
      if (tries >= 10) clearInterval(timer);
    }, 1500);
  }

  async function reveal(orderId: number) {
    try {
      const res = await api.orderSecrets(userId, orderId);
      setSecrets((s) => ({ ...s, [orderId]: res.items }));
    } catch (err) {
      setFailed(err instanceof Error ? err.message : "Could not load your items.");
    }
  }

  return (
    <>
      <Panel title="Catalogue">
        {ok && <Banner tone="ok" onDismiss={() => setOk(null)}>{ok}</Banner>}
        {failed && <Banner tone="bad" onDismiss={() => setFailed(null)}>{failed}</Banner>}

        {products.error ? (
          <ErrorState error={products.error} onRetry={products.reload} />
        ) : (
          <>
            <table>
              <thead>
                <tr>
                  <th>Product</th><th>Type</th><th className="num">Price</th>
                  <th className="num">Stock</th><th />
                </tr>
              </thead>
              {products.loading ? (
                <LoadingRows cols={6} />
              ) : (
                <tbody>
                  {products.data!.map((p) => (
                    <tr key={p.id}>
                      <td className="title">{p.title}</td>
                      <td className="dim">{p.kind.replace(/_/g, " ")}</td>
                      <td className="num"><Money cents={p.unit_price_cents} /></td>
                      <td className="num">{p.available === 0 ? <span className="dim">0</span> : p.available}</td>
                      <td style={{ textAlign: "right", width: "1%" }}>
                        <button
                          type="button"
                          onClick={() => buy(p)}
                          disabled={busyId === p.id || p.available === 0}
                        >
                          {p.available === 0 ? "Sold out" : busyId === p.id ? "Placing…" : "Buy"}
                        </button>
                      </td>
                    </tr>
                  ))}
                </tbody>
              )}
            </table>
            {!products.loading && products.data!.length === 0 && (
              <Empty title="Nothing for sale" hint="Run the seeder to load the demo catalogue." />
            )}
          </>
        )}
      </Panel>

      <Panel
        title="My orders"
        note="Buying holds the stock; paying is a separate step, as it is in a real checkout. The order becomes delivered only once the provider's callback reaches us, which is deliberately delayed and sometimes duplicated. Unpaid orders release their stock after 15 minutes."
      >
        {orders.error ? (
          <ErrorState error={orders.error} onRetry={orders.reload} />
        ) : (
          <>
            <table>
              <thead>
                <tr>
                  <th>ID</th><th>Product</th><th className="num">Paid</th>
                  <th>Status</th><th>Items</th><th className="num">Checkout</th>
                </tr>
              </thead>
              {orders.loading ? (
                <LoadingRows cols={6} />
              ) : (
                <tbody>
                  {orders.data!.map((o) => (
                    <tr key={o.id}>
                      <td className="id">{o.id}</td>
                      <td className="title">{o.title}</td>
                      <td className="num"><Money cents={o.amount_cents} /></td>
                      <td><Status state={o.state} /></td>
                      <td>
                        {o.state !== "delivered" ? (
                          <span className="dim">—</span>
                        ) : secrets[o.id] ? (
                          secrets[o.id].map((s) => <code key={s} className="secret">{s}</code>)
                        ) : (
                          <button type="button" className="link" onClick={() => reveal(o.id)}>
                            Reveal keys
                          </button>
                        )}
                      </td>
                      <td className="num">
                        {o.state === "pending_payment" ? (
                          <button
                            type="button"
                            disabled={busyId === -o.id}
                            onClick={() => pay(o)}
                          >
                            {busyId === -o.id ? "Paying…" : `Pay ${money(o.amount_cents)}`}
                          </button>
                        ) : (
                          <span className="dim">—</span>
                        )}
                      </td>
                    </tr>
                  ))}
                </tbody>
              )}
            </table>
            {!orders.loading && orders.data!.length === 0 && (
              <Empty title="No orders yet" hint="Buy something above to see it here." />
            )}
          </>
        )}
      </Panel>
    </>
  );
}
