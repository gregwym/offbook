# ADR 0009: PII Orphan-Cleanup Policy on Soft-Delete

## Status

Superseded by [ADR 0046](0046-private-fields-with-their-rows.md). The full text is in the git history of this file.

## What still holds

Hiding an account keeps its private details, so that restoring it restores all of it. Removing the row removes them.
