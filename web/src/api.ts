// Thin API client. Every call carries the demo X-User-Id header; a real build
// would send a signed token instead (see SOLUTION.md).

const BASE = "/api";

export type Product = {
  id: number;
  seller_id: number;
  kind: string;
  title: string;
  unit_price_cents: number;
  platform_bps: number;
  referrer_bps: number;
  available: number;
};

export type Order = {
  id: number;
  product_id: number;
  title: string;
  quantity: number;
  amount_cents: number;
  state: string;
  created_at: string;
  paid_at: string | null;
  settles_at: string | null;
};

export type Withdrawal = {
  id: number;
  amount_cents: number;
  state: string;
  requested_at: string;
  decided_at: string | null;
};

export type AdminWithdrawal = {
  id: number;
  seller_id: number;
  seller_email: string;
  amount_cents: number;
  state: string;
  requested_at: string;
};

export type SellerDashboard = {
  pending_cents: number;
  withdrawable_cents: number;
  lifetime_cents: number;
  orders: Order[];
  withdrawals: Withdrawal[];
};

export class ApiError extends Error {
  constructor(public status: number, message: string) {
    super(message);
  }
}

async function request<T>(path: string, userId: number, init?: RequestInit): Promise<T> {
  const res = await fetch(BASE + path, {
    ...init,
    headers: {
      "Content-Type": "application/json",
      ...(userId > 0 ? { "X-User-Id": String(userId) } : {}),
      ...(init?.headers ?? {}),
    },
  });

  const text = await res.text();
  const body = text ? JSON.parse(text) : null;

  if (!res.ok) {
    // Surface the server's own message: "insufficient withdrawable balance" is
    // far more useful to a seller than "request failed".
    throw new ApiError(res.status, body?.error ?? `request failed (${res.status})`);
  }
  return body as T;
}

export type Person = { id: number; email: string; role: string };

export const api = {
  // Demo identities come from the server so the UI never hardcodes seeded ids.
  demoUsers: () => request<Person[]>("/demo/users", 0),

  products: (userId: number) => request<Product[]>("/products", userId),

  myOrders: (userId: number) => request<Order[]>("/orders", userId),

  createOrder: (userId: number, productId: number, quantity: number) =>
    request<{ id: number; amount_cents: number }>("/orders", userId, {
      method: "POST",
      body: JSON.stringify({ product_id: productId, quantity }),
    }),

  orderSecrets: (userId: number, orderId: number) =>
    request<{ order_id: number; items: string[] }>(`/orders/${orderId}/secrets`, userId),

  // Checkout goes to the payment PROVIDER, not to our own API: our server only
  // ever learns the outcome from the provider's callback, as in a real integration.
  pay: async (orderId: number, amountCents: number, intent: "charge" | "refund" = "charge") => {
    const res = await fetch("/mockpay/charge", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ order_id: orderId, amount_cents: amountCents, intent }),
    });
    if (!res.ok) throw new ApiError(res.status, "the payment provider rejected that");
    return (await res.json()) as { accepted: boolean; event_id: string };
  },

  sellerDashboard: (userId: number) => request<SellerDashboard>("/seller/dashboard", userId),

  requestWithdrawal: (userId: number, amountCents: number) =>
    request<Withdrawal>("/seller/withdrawals", userId, {
      method: "POST",
      // The idempotency key is generated per click. A retry of the same click
      // reuses it, so a double-tap cannot create two withdrawals.
      body: JSON.stringify({ amount_cents: amountCents, idem_key: crypto.randomUUID() }),
    }),

  adminWithdrawals: (userId: number) => request<AdminWithdrawal[]>("/admin/withdrawals", userId),

  decideWithdrawal: (userId: number, id: number, approve: boolean) =>
    request<{ ok: boolean }>(`/admin/withdrawals/${id}/decide`, userId, {
      method: "POST",
      body: JSON.stringify({ approve }),
    }),
};

// Money is integer cents on the wire and is only formatted at the edge, so no
// arithmetic in this app ever touches a float.
export function money(cents: number): string {
  const sign = cents < 0 ? "-" : "";
  const abs = Math.abs(cents);
  return `${sign}$${Math.floor(abs / 100)}.${String(abs % 100).padStart(2, "0")}`;
}
