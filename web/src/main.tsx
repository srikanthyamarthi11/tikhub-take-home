import React, { useState } from "react";
import { createRoot } from "react-dom/client";
import { api, type Person } from "./api";
import { useAsync } from "./useAsync";
import { SellerView } from "./SellerView";
import { BuyerView } from "./BuyerView";
import { AdminView } from "./AdminView";
import { ErrorState } from "./ui";
import "./styles.css";

const ROLE_ORDER = ["buyer", "seller", "admin"];

const GROUP_LABEL: Record<string, string> = {
  buyer: "Buyers — browse and purchase",
  seller: "Sellers — earnings and payouts",
  admin: "Admins — approve withdrawals",
};

const SUBTITLE: Record<string, string> = {
  admin: "Payout approvals",
  seller: "Seller settlement",
  buyer: "Storefront",
};

function App() {
  // Identities are fetched, not hardcoded: seeded ids change between runs.
  const people = useAsync<Person[]>(() => api.demoUsers(), []);
  const [chosen, setChosen] = useState<number | null>(null);

  if (people.loading) {
    return <div className="app"><p className="state">Loading…</p></div>;
  }
  if (people.error) {
    return (
      <div className="app">
        <ErrorState error={`${people.error} — is the API running on :8080?`} onRetry={people.reload} />
      </div>
    );
  }

  const selectable = people.data ?? [];
  const who =
    selectable.find((p) => p.id === chosen) ??
    selectable.find((p) => p.role === "buyer") ??
    selectable[0];

  if (!who) {
    return <div className="app"><p className="state">No demo users. Run the seeder.</p></div>;
  }

  return (
    <div className="app">
      <header className="topbar">
        <h1>Marketplace</h1>
        <span className="sub">{SUBTITLE[who.role] ?? "Storefront"}</span>
        <span className="spacer" />
        <div className="identity">
          <label htmlFor="who">Signed in as</label>
          <select id="who" value={who.id} onChange={(e) => setChosen(Number(e.target.value))}>
            {/* Grouped by role: nine bare emails say nothing about who does what. */}
            {ROLE_ORDER.map((role) => {
              const group = selectable.filter((p) => p.role === role);
              if (group.length === 0) return null;
              return (
                <optgroup key={role} label={GROUP_LABEL[role]}>
                  {group.map((p) => (
                    <option key={p.id} value={p.id}>{p.email}</option>
                  ))}
                </optgroup>
              );
            })}
          </select>
        </div>
      </header>

      <main>
        {who.role === "admin" ? <AdminView userId={who.id} />
          : who.role === "seller" ? <SellerView userId={who.id} />
          : <BuyerView userId={who.id} />}
      </main>
    </div>
  );
}

createRoot(document.getElementById("root")!).render(
  <React.StrictMode>
    <App />
  </React.StrictMode>,
);
