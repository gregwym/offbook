# ADR 0012: AI provider resolution and household context

## Status

Superseded by [ADR 0037](0037-global-ai-use-cases.md) for connections and keys, by [ADR 0044](0044-one-book.md) for household access, and by [ADR 0005](0005-pluggable-ai.md), which records that the assistant was removed. The full text is in the git history of this file.

## What still holds

A saved key is encrypted with a key derived from `SESSION_SECRET`, is decrypted only for the request that uses it and is never shown again.
