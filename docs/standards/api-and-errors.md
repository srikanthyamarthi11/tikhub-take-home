# API and errors

How HTTP handlers authenticate, validate and report errors. Handlers live in `internal/httpapi/`.

## Layers

- **Do:** keep handlers thin: authenticate, parse, validate, call one `store` method, map the result to a status.
- **Do:** keep all SQL in `store`. `httpapi` has three raw queries today (`demoUsers`, `adminListWithdrawals`, `requireRole`). Move each into `store` when you touch it.
- **Don't:** put a business rule in a handler. A handler does not decide whether an order may move state.

## Authentication and roles

- **Today:** identity is an `X-User-Id` header. It is a stub for the demo, and anyone can claim any id.
- **Do:** treat the header as the only thing to replace. Everything downstream reads a `userID` returned by `requireUser`.
- **Do:** scope every query by the caller's id in SQL (`WHERE buyer_id = $1`). Never fetch by id and filter in Go.
- **Do:** return 404, not 403, for another user's resource. A 403 confirms the id exists.
- **Do:** check the role once per request in `requireRole`, not in the store.

## The payment callback

`POST /api/payments/callback` is the most sensitive endpoint, because it releases goods and moves money.

- **Do:** verify an HMAC-SHA256 signature over the raw body and a timestamp, using a secret shared with the provider. Reject a missing or wrong signature with 401 before anything is written.
- **Do:** reject a timestamp outside a short window, to stop replay of an old body.
- **Don't:** trust `occurred_at` for any money decision. Use the time we recorded it.
- **Don't:** let the browser start a charge with an amount or an intent. Add `POST /api/orders/{id}/checkout`. The server reads the order, then calls the provider with the order's amount and the intent `charge`. A refund is started only from a server-side admin action.
- **Do:** answer 202 for a duplicate. A non-2xx answer makes the provider retry for ever.

## Requests

- **Do:** wrap the body in `http.MaxBytesReader` and call `DisallowUnknownFields` on the decoder.
- **Do:** validate every field before the store call. The store's checks are a backstop, not the first line.
- **Do:** set `ReadTimeout`, `WriteTimeout` and `IdleTimeout` on the server, as well as `ReadHeaderTimeout`.
- **Do:** configure CORS to the real origin, or remove it when the UI uses a same-origin proxy.

## Errors

| Situation | Status | How |
| --- | --- | --- |
| Malformed body, bad field | 400 | validated in the handler |
| Missing or unknown identity | 401 | `requireUser` |
| Wrong role | 403 | `requireRole` |
| Not found, or not yours | 404 | sentinel error from `store` |
| Request is fine but state forbids it (out of stock, insufficient funds, already decided) | 409 | sentinel error from `store` |
| Anything unexpected | 500 | `s.fail`: log the detail, return a generic message |

- **Do:** return a sentinel error from `store` for every case in the table, and map it with `errors.Is`.
- **Do:** log the detail and return a plain message on a 500. Table names and ids do not go to the client.
- **Don't:** return `fmt.Errorf("store: product %d not found")` for a normal outcome. It becomes a 500. Unknown product, inactive product and a non-positive withdrawal amount are known examples. Use `ErrProductNotFound`, `ErrProductInactive` and a 400.

## Logging

- **Do:** log method, path, status, duration and a request id on every request. `withLogging` logs everything except status and id.
- **Do:** pass the request id into the store's log lines through the context.
- **Don't:** log a secret, a decrypted key, or a request body.

## Secrets at rest

- **Do:** seal every license key with AES-256-GCM before it is stored.
- **Do:** prefix the ciphertext with a key version so keys can be rotated.
- **Do:** bind the row id as additional authenticated data, so a ciphertext cannot be swapped between rows.
- **Do:** decrypt only in `OrderSecrets`, and only for the buyer of a `delivered` order.

## Frontend

- **Do:** keep one `request()` function that sends the identity header and turns a non-2xx answer into an `ApiError` with the server's message.
- **Do:** every view handles loading, empty and error states.
- **Do:** create the idempotency key for a withdrawal once per click and keep it until the request succeeds. Today a new key is made on every call, so the comment in `api.ts` is wrong.
- **Do:** clear any timer in an effect cleanup. `pollUntilSettled` does not, so it keeps polling after the user switches.
- **Don't:** compute money from a list in the browser. The seller chart sums the last 50 orders. Return aggregates from the API, net of refunds and excluding states that did not settle.
- **Do:** show the figure the withdrawal check uses (withdrawable minus open requests), so the button and the server agree.

## Before you add an endpoint

1. Is the caller identified and the role checked?
2. Is every query scoped by the caller's id in SQL?
3. Does every expected failure have a sentinel error and a non-500 status?
4. Is the body size-limited and unknown fields rejected?
5. If it moves money, does it take a client idempotency key?
6. Is there a test that calls it over HTTP?
