# Standards

Read only the file for the area you change.

| Touching | Read |
| --- | --- |
| An amount, a split, a ledger posting, an account, a balance, a withdrawal | [money-and-ledger.md](money-and-ledger.md) |
| An order or event state change, a lock, a sweep, a retry, anything triggered by a callback | [concurrency-and-idempotency.md](concurrency-and-idempotency.md) |
| An HTTP handler, an error, authentication, the payment callback endpoint | [api-and-errors.md](api-and-errors.md) |
| A test, or the verification script | [testing.md](testing.md) |

**Existing code breaks some of these rules.** Do not copy a violation you find nearby. Fix one when your task changes that code.

**If a rule seems wrong, ask.** Do not change a rule to fit your code. If you rename or move code that a standard names, update the name in the standard.
