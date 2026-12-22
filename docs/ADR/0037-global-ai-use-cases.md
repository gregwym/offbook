# ADR 0037 · Global AI connections and per-use-case choices

Accepted for [#960](https://github.com/gregwym/offbook/issues/960). Supersedes the per-user provider, key, model and categorization-consent parts of [ADR 0012](0012-ai-provider-resolution-and-household-routing.md), [ADR 0019](0019-ai-assisted-statement-import.md), [ADR 0022](0022-ai-transaction-categorization.md) and [ADR 0035](0035-category-patterns.md). Account visibility, household membership, chat history access and per-account data permissions are unchanged.

## Context

AI providers were configured per user, which made one instance pay for, explain and audit several unrelated keys and could select different providers for the same household conversation. The administrator needs shared connections, while each use case (categorization, statement extraction, personal Q&A and household Q&A) needs its own model and thinking depth. Existing personal settings have no record proving that their owner consented to shared use.

## Decision

**Data.** `ai_connections` holds each provider's protocol, address and encrypted key. `ai_use_cases` holds one row per use case with its connection, model, thinking depth and the time it was turned on. Neither has a user or household key. A key is decrypted only for the request that uses it and is never shown again.

**Who.** An administrator manages both, checked on the server from the session user. Everyone else sees which service each enabled use case uses and what it receives.

**Saving.** Save applies at once for everyone and the last save wins. The page explains the effect next to the button and asks for no extra acknowledgement. A connection's address and protocol are fixed; use another address by adding a connection.

**Models and thinking depth.** The model picker lists what the connection returns and accepts any typed ID. Claude and Ollama report the depths each model accepts, so those are offered. OpenAI compatible services do not, so the protocol's usual depths are offered. Offbook keeps no list of model names, never blocks a save because it cannot read a model's metadata, and refuses only a depth the provider says the model does not accept. `Model default` sends no depth.

**Runtime.** Every AI request reads its use case's row. There is no per-user fallback. Automatic categorization covers transactions that arrive after it is turned on. Changing its model keeps that start time, and work already queued continues with the new model. The background daily limit `AI_CATEGORIZE_DAILY_BUDGET` applies to automatic categorization only; an analysis the owner starts is never held back by it.

**Test.** `Test classification` sends one made-up expense through the ordinary categorization call with whichever connection, model and depth is saved. It takes no input and writes nothing.

**Cost.** Estimates use the price table for the official OpenAI address. Any other price is shown as unknown and blocks nothing.

**Statement extraction.** The import page shows the destination and sends the file only after `Send & preview`. The request carries the settings version the page showed, so a file never goes to a destination the owner did not see. One staged file is sent at most once; a restart never resends it. See [ADR 0019](0019-ai-assisted-statement-import.md).

## Upgrade

Migration 80 removes the unused per-user AI columns, the adoption of a personal connection and the revision counters. Connections, use cases and their start times are kept.

## Consequences

Household members share one bill, managed by the administrator. Changing a login never changes an AI target, and ledger and chat permissions still apply per session. CSV import and bank sync work with AI off.
