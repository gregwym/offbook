# ADR 0034 · Organizing new and existing transactions

Accepted for [#815](https://github.com/gregwym/offbook/issues/815). Updates sections 2, 3 and 5 of [ADR 0022](0022-ai-transaction-categorization.md).

[ADR 0035](0035-category-patterns.md) replaces merchant-only inference, automatic bank review and the historical preview flow. Rule, personal tag and undo semantics remain.

## Context

Bank and file imports left resolved transactions in the review inbox. The retired daily AI job could not resolve the backlog for users who keep AI off. Replaying rules alone requires an existing rule and can also hide rows or rename merchants. Product reference: [Monarch transaction rules](https://help.monarch.com/hc/en-us/articles/360048393372-Transaction-Rules).

## Decision

Keep first-match rules. For new flows without a rule category, reuse a unanimous manual category (`history`) for the same owner, account, asset, payment direction and normalized merchant. Reuse tags shared by at least two such examples. This repetition requirement avoids copying a one-off label. Conflicting categories stop inference. Otherwise try a saved verdict above or at the configured confidence threshold when AI is enabled, then the incoming bank mapping. Successful decisions leave the inbox. A hold that first qualifies at posting takes the new rule’s category and tags on the same row. A later replay preserves owner edits. Single and bulk clears record a manual choice even on manually entered rows. File extraction checks are separate.

Use the existing rule preview, apply log and undo for the explicit `organize` scope. Check populated categories too. Preserve manual decisions, splits, transfers, restored deletions, merchant names and visibility. Only replace labels recorded in `auto_tags`. Each rule or history decision records only its actual additions. Editing tags retains ownership of unchanged labels and forgets removed labels. Manually re-adding one makes it personal. There is no removal history. Undo restores `prev_auto_tags` and the visible tags together. For legacy data, untouched imports and unchanged rule-run deltas establish provenance. Other labels stay personal because a matching name alone cannot prove origin. A previous bank default alone cannot validate itself. A new import or server start never triggers this historical pass.

## Consequences

Import and organization make no provider calls for categorization. The commit-driven automatic classification worker keeps the existing budget and respects reviewed flows, manual choices, rules and conflicting histories. A concurrent edit wins over a stale verdict. Old category clears without recorded provenance cannot be distinguished from missing assignments. The inbox groups by merchant before pagination. A large group may span pages. See `TestService_SyncTransactions_PostedAdoptsPendingFirstRule`, `TestOrganize_ManualClear`, `TestOrganize_ImportAndRepeat`, `TestOrganize_ExistingCorrectRepeatUndo`, `TestOrganize_DailyVerdictCannotOverwriteEdits` and `TestPlaidSync_CategoryMappingFirstPass_AndPreservesUserChoiceOnReSync`.
