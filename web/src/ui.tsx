import type { ReactNode } from "react";
import { money } from "./api";

export function Panel({ title, note, actions, children }: {
  title: string;
  note?: string;
  actions?: ReactNode;
  children: ReactNode;
}) {
  return (
    <section className="panel">
      <header className="panel-head">
        <h2>{title}</h2>
        {actions}
      </header>
      {note && <p className="panel-note">{note}</p>}
      {children}
    </section>
  );
}

/** Money is right-aligned, tabular, and red when negative — a debt should read as one. */
export function Money({ cents }: { cents: number }) {
  return <span className={`money${cents < 0 ? " is-neg" : ""}`}>{money(cents)}</span>;
}

const TONE: Record<string, string> = {
  delivered: "ok", paid: "ok", approved: "ok",
  pending_payment: "wait", requested: "wait",
  refunded: "bad", unfulfillable: "bad",
  expired: "off", rejected: "off",
};

/** A dot plus plain text scans faster down a column than a row of filled pills. */
export function Status({ state }: { state: string }) {
  return <span className={`status status-${TONE[state] ?? "off"}`}>{state.replace(/_/g, " ")}</span>;
}

/** Skeleton rows, so the table does not jump when the data lands. */
export function LoadingRows({ cols, rows = 3 }: { cols: number; rows?: number }) {
  return (
    <tbody aria-busy="true">
      {Array.from({ length: rows }, (_, r) => (
        <tr key={r}>
          {Array.from({ length: cols }, (_, c) => (
            <td key={c}><div className="skeleton" style={{ width: c === 1 ? "60%" : "40%" }} /></td>
          ))}
        </tr>
      ))}
    </tbody>
  );
}

export function Empty({ title, hint }: { title: string; hint?: string }) {
  return (
    <p className="state state-empty">
      <strong>{title}</strong>
      {hint}
    </p>
  );
}

export function Banner({ tone, children, onDismiss }: {
  tone: "ok" | "bad";
  children: ReactNode;
  onDismiss?: () => void;
}) {
  return (
    <div className={`banner banner-${tone}`} role={tone === "bad" ? "alert" : "status"}>
      <span>{children}</span>
      {onDismiss && <button type="button" className="link" onClick={onDismiss}>Dismiss</button>}
    </div>
  );
}

export function ErrorState({ error, onRetry }: { error: string; onRetry?: () => void }) {
  return (
    <div className="state" role="alert">
      <strong style={{ display: "block", color: "var(--neg)", marginBottom: 6 }}>Could not load this</strong>
      <span>{error}</span>
      {onRetry && (
        <div style={{ marginTop: 10 }}>
          <button type="button" onClick={onRetry}>Retry</button>
        </div>
      )}
    </div>
  );
}
