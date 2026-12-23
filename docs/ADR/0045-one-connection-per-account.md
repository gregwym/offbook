# ADR 0045: An account follows one bank connection

## Status

Accepted. Where records and IDs are stored is now in [ADR 0049](0049-source-records.md). Replaces what [ADR 0036](0036-transfers-by-category.md) and [ADR 0039](0039-reconciliation-unmatched-transfers.md) kept about linked transfers, and the connection parts of [ADR 0025](0025-unified-mcp.md) that [ADR 0042](0042-one-change-path.md) had left in the sync code. Partial success ([ADR 0011](0011-plaid-sync-partial-success.md)), hourly polling ([ADR 0033](0033-hourly-plaid-sync.md)) and openings ([ADR 0023](0023-confirm-reconciliation-differences.md)) are unchanged.

## Context

Connecting a bank again gives every account and transaction a new Plaid ID. The old sync kept both sets of IDs. An account had several links, each with a state, and a table of aliases said which new ID meant which old entry. Whenever the match was not certain the owner had to answer per transaction, and nothing from that connection was booked until they had. Around it grew ways to repair what this left behind: undo a replacement, preview and import saved originals, recover entries from an old connection, and a command that rebuilt the book. Together they were larger than the sync.

Moving money between accounts had the same shape. Reports had stopped looking at linked pairs long ago, yet the links, a flag on every row and a table of dismissed suggestions were still there.

## Decision

**One connection holds an account** (`accounts.plaid_item_id`, `accounts.plaid_account_id`), and that connection's IDs find the entries in the book. There is no alias table.

**A newer connection takes over by itself.** When one reports an account that Offbook recognizes by mask, name and type, it becomes the holder. Its sync position is cleared, so the bank sends the whole history again, and each row is matched one to one with an entry already in the book: the same asset and amount, on the same day, preferring the same wording. What is left pairs up within five days, as many as possible. A match puts the new record behind the entry and keeps everything the owner did to it. A row without a match is booked as new. An older connection stands by: Offbook keeps what it sends and books nothing. Disconnecting the newer one lets the older one take the account back in the same way.

**Offbook asks one question**, and only when it cannot tell which account it is looking at, for example because the last digits are missing or the name differs: is this one you already have, or a separate one? Other accounts on the connection sync meanwhile.

**Repair is reading again.** `refresh` over MCP clears the position and syncs. Reading a history twice changes nothing: the same IDs find the same entries, and what the owner deleted stays deleted. Everything else about an entry is an ordinary correction with an ordinary undo.

**What the bank sent is kept** as it arrived (`source_records`), with what became of it. It explains an entry. It is not a second way to write one.

**A transfer is a category.** Rows are never linked as a pair and carry no flag. `transfer_pair_id` only joins a trade with the cash that paid for it.

## Alternatives

- *Keep the old IDs as the real ones and translate.* Every reader, the removal of an entry and the next replacement need the translation, for good.
- *Ask about each uncertain transaction.* A wrong guess here is one duplicate or one missing entry that the balance check shows and a correction fixes. Holding back a whole bank for it costs more.
- *Import a repair from saved originals.* The bank still has the history, and reading it again takes the same path as every other sync.

## Consequences

Two identical purchases on one day may exchange their IDs when a connection is replaced. Nothing the owner sees changes, because they are the same in every field that was compared.

If a bank reports an old transaction with another amount on the new connection, or moves its date by more than five days, it can appear twice. The balance check shows the difference and the duplicate is deleted once.

Migration 85 gives entries matched through an alias the ID their current connection uses, then drops the alias table, the link states, the transfer flag and the dismissed suggestions. Entries, saved originals and the owner's edits are kept. A connection that was still waiting for an answer reads its history again.

See `TestReplacingAConnection`, `TestAccountIDChange`, `TestAskWhichAccount` and `TestReadHistoryAgain`.
