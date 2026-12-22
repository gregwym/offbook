# From issue to release

1. Search open issues and PRs. Record the user action, the expected result and a reproducible example on one issue. Keep account data and credentials out of anything public.
2. Give related work in one module a single owner, in one worktree. Changes to the same files wait for each other.
3. Get the owner's approval before a change to permissions, credentials, external data flows, storage, CI or deployment, and quote it on the PR.
4. Merge by squash once every check has passed and an independent reviewer has approved the same commit. A new push needs a new review.

## Releases

Every PR runs [CI](../../.github/workflows/ci.yml). A push to `main` publishes images only when `frontend/package.json` and `acceptance/package.json` [advance together](../../scripts/release_version.py), so unreleased work can sit on `main`.

- **Feature, UX and docs PRs** leave both versions alone.
- **A batch release** is one PR that changes only the two versions and lists the PRs since the last release: minor for features, patch for fixes.
- **A production hotfix** carries its own patch bump and goes first. If unreleased features are already on `main`, keep the fix apart from them.
- **To deploy**, take the two `sha-<commit>` images of the release run, note the running pair as the way back, and check [health](../ops/deploy-rollback.md) and the affected screen afterwards.
