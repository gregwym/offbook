# ADR 0003: PII Isolation via Dedicated Table

## Status

Superseded by [ADR 0046](0046-private-fields-with-their-rows.md). The full text is in the git history of this file.

## What still holds

Holder name, full account number, routing number and address are never part of an account response, and never reach AI or MCP. The web app reads them through their own endpoint.
