# ADR 0034 · Organizing new and existing transactions

## Status

Superseded by [ADR 0043](0043-one-classification-flow.md). The full text is in the git history of this file.

## What still holds

The first matching rule wins. A merchant the owner always filed the same way follows that history. Every bulk change is one run that can be undone, and undo keeps rows edited since. Tags added by automation are listed in `auto_tags`, so undo and a changed rule remove only those.
