# ADR 3: Bounded target-branch integration

## Decision

A conflicted Renovate pull request whose CI failed can integrate its target branch through the existing checked `Push` effect. The workflow keeps its publish-time cooldown, attempt cap, and pending trust hold. Normal build repair still uses the existing secretless sandbox. It never merges a pull request or force-updates a ref.

Let O be the merge base, H the pinned pull-request head, and B the current target ref tip, read independently of the pull request's potentially stale `base.sha`. Support is limited to one modified existing regular, non-executable UTF-8 file. O, H, and B must have the same line count; H must change exactly one line from O, and B must change that same line differently. The common non-whitespace prefix and common suffix of O and H must survive in B, tying the changed line to the same declaration. Insertions, deletions, renames, binary content, extra updated files, and paths denied by patch policy are unsupported.

Preparation computes B with the selected H line substituted at that position. The workflow maps the recorded, tainted expected bytes into a tainted patch without invoking a model or reading old-head failure logs. All other bytes of B survive exactly. The existing update-retention and patch-policy checks still apply, including the rejection of executable mode and conflict markers. No inference is needed because deterministic code already specifies the only valid result.

The forge independently rechecks policy, the comparison's one-file scope, O/H/B regular-file blobs, the exact resolution bytes, and the pinned B tree. It overlays only the accepted file on B's tree and creates a commit with parents H and B. The pending trust status is posted before a non-forced update of the pull request's own branch. Both tips are re-read just before publication. GitHub's ref update is not an atomic compare-and-swap on both H and B, so a race remains after that final read; fresh CI and repository rules remain necessary.

## Consequences

This is not a general conflict resolver or a build repair in the same attempt. Unsupported preparation stops with an error that leaves the pull request for Renovate or a person. After an integration push, fresh CI decides whether another repair is needed. The report still categorizes conflicts as waiting for Renovate rather than performing the extra O/H/B reads needed to predict this narrow exception.

Preparation reads and expected content are recorded through `Cx.observe`. Integration metadata travels with the existing push outbox entry; old entries default to head-only pushes. No new effect, provider capability, limit, or dependency is introduced.
