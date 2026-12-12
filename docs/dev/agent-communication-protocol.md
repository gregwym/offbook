# Delivery from issue to verification

1. Search existing issues and PRs. Record the user action, expected outcome, reproducible example, dependencies and exclusions on one issue. Keep account data and credentials out of public evidence.
2. Pick a small [milestone](https://github.com/gregwym/offbook/milestones) by impact and dependency. Keep one active owner per module. Queue related issues with that owner and sequence changes to shared code.
3. Classify the change before implementation. Obtain approval for high-risk work. Record behavior, relevant tests, known gaps and rollback on the PR.
4. Require all applicable checks and an independent review on the same head. Recheck any new head. Squash only when the PR merges cleanly and stays within approval. See [QA](../QA.md).

## Why we release in batches

The [previous workflow](https://github.com/gregwym/offbook/blob/742294f737b4719cda945ce1313d38b4ecdcf5c2/.github/workflows/ci.yml#L343-L403) built both images on every push to `main`. Even a docs merge could trigger a build and prevent an earlier release from updating `latest`.

Under [#801](https://github.com/gregwym/offbook/issues/801), one version change identifies a batch. [CI](../../.github/workflows/ci.yml) checks every PR. A push to `main` publishes images only after checks pass and [both versions advance together](../../scripts/release_version.py). Tag updates run one at a time. Each run checks both versions on `main` again, so an ordinary merge leaves the release eligible and a newer version blocks an old retry.

CI builds both services from the same commit. A version check alone cannot exclude an unfinished feature from an urgent fix. Holding features on branches delays integration and can cause merge conflicts, but keeps the hotfix path clear without a separate release branch.

## Release checklist

- **Feature, UX or docs** PRs leave versions unchanged. Merge features together once the whole batch is approved, reviewed and ready.
- **Production hotfixes** go first. Compare the candidate with the live release. If unrelated features have landed, isolate them before merging the fix. Bump the patch version in both `frontend/package.json` and `acceptance/package.json` in the fix PR.
- **Batch releases** use one PR that changes only those two versions. List the included PRs since the previous release. Bump minor for features or patch for fixes only. Recheck the base and both versions immediately before merge.
- **Before deployment**, verify each service's `latest` digest against its own `sha-<full-commit>` image for the same release. Retry a failed publish on the release run. A code fix needs a fresh version. See [NAS image references](../../README.md#prebuilt-images-for-an-x86-64-nas).
- **For deployment**, give operations the matched pair, release run, rollback point and user checks. Record deployment and health separately from merge. After the health check, an independent reviewer verifies the user path and records the result for the module owner. Leave unresolved work on its issue.

This guide replaces the merge and handoff rules in the [local loop](autonomous-delivery.md) and [cloud pilot](autonomous-product-workflow.md). The [earlier checkpoint format](https://github.com/gregwym/offbook/blob/742294f737b4719cda945ce1313d38b4ecdcf5c2/docs/dev/agent-communication-protocol.md) and [QA history](https://github.com/gregwym/offbook/issues/485) remain available. The [#423 closure check](../product/EXPERIENCE-MATURITY-GATE.md) still applies to that product goal.
