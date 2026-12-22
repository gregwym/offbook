# ADR 0005: Pluggable AI providers

## Status

Accepted. The assistant this ADR started with was removed; see below. Connections and use cases are in [ADR 0037](0037-global-ai-use-cases.md).

## Context

Offbook asks a model two things: which category a merchant belongs to, and what a statement says. The owner chooses between a cloud service and a model at home, by quality and by what they are willing to send.

## Decision

Support three protocols: OpenAI-compatible, Claude and Ollama. Each use case calls the connection the administrator chose, over plain HTTP and without an SDK. A new service that speaks one of the protocols needs no code. A new protocol implements classification, statement extraction and the model list in `internal/service/ai`.

A model answers a question. Ordinary code checks the answer and writes the book.

## No built-in assistant

Earlier versions had a chat page with its own streaming clients and a prompt built from the reports. The page had been unreachable for a long time, while its API, settings and prompt remained. They are gone. To talk about the book, connect an assistant through MCP: it reads the same reports, can correct records, and every correction can be undone ([ADR 0042](0042-one-change-path.md)).

Conversations from those versions are kept and readable in the MCP views `advisor.threads` and `advisor.messages`. A shared one is readable by the current members of its household only.
