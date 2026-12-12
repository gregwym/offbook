# Offbook vision and near-term plan

A self-hosted book should make a household's money easy to check without giving up control of its data. Someone should be able to trace a number to the underlying activity, distinguish an unknown amount from zero and decide what their household can see.

## Delivery order

1. **Protect ledger accuracy.** Keep reported cash and security movements in their own units. Preserve existing openings and manual edits on repeat sync.
2. **Explain historical net worth.** Fill supported price gaps. Verify missing cash observations separately, with prices held fixed.
3. **Make reconciliation understandable.** Show the reported and recorded balances together, explain the difference and let the owner decide on adjustments. Check incomplete portfolio values within the existing sharing rules.

Use Plaid first where available. Keep statements for fallback and cross-checks. Follow the [product contract](product/PRODUCT-CONTRACT.md) and the [monthly acceptance scenario](product/DAILY-DRIVER-V1.md).

[GitHub Issues](https://github.com/gregwym/offbook/issues) holds the backlog. [Milestones](https://github.com/gregwym/offbook/milestones) define batch membership and order. [Unscheduled issues](https://github.com/gregwym/offbook/issues?q=is%3Aissue%20is%3Aopen%20no%3Amilestone) stay open until there is evidence to resolve them. See [delivery](dev/agent-communication-protocol.md) for release rules.

[Earlier milestones and checklists](https://github.com/gregwym/offbook/blob/742294f737b4719cda945ce1313d38b4ecdcf5c2/docs/ROADMAP.md) · [Original readiness review](PRODUCTION-READINESS.md)
