# GoSuda Engineering Feedback Loop (`//corp/retrospect-insights`)

Internal-only (`//corp/*`, never exported to public mirrors) hub for reducing AI steering turns across `gosuda` projects via [`AgentRetrospect`](https://github.com/gosuda/AgentRetrospect).

## Privacy Boundary (Option B)

- **1st-stage raw transcripts (`Pebble`) stay 100% local** on each member's workstation (`RETROSPECT_HOME/pebble`). Raw chat text, local filesystem paths, and session logs never enter Git.
- **Distilled cards and member-attributed aggregate counts live here**:
  - `gosuda/`: Shared organization engineering rules (`set require-review`). Compiled active rules are synced to `.agents/rules/gosuda-judgment.md` so every `gosuda/0` workspace gets them with zero setup.
  - `<github-login>/`: Member-owned judgment cards and privacy-safe steering telemetry (`<github-login>/OWNERS` grants immediate self-service `git ws-land`).

## Engineering judgments only

An owner is not a scope. Use `global` for cross-project invariants, `trait` for a technology or domain, and `project` for one repository. Each rule needs a concrete engineering impact, a falsifiable check and evidence. Never promote conversation style, agent configuration, reminders or one-off tasks. The host-wide file receives only `global`; mount context-specific rules with `retrospect insight mount --user gosuda --dir corp/retrospect-insights --trait go --project portal-tunnel`.

## Quick Workflow

```bash
# 1. Keep gosuda rules in the workspace; sync personal global judgments to home files.
bash .agents/scripts/retrospect-sync.sh

# 2. Export privacy-safe steering counts (requests/session, turn buckets, rule recurrence)
bash .agents/scripts/retrospect-sync.sh --telemetry latest --project github.com/gosuda/portal-tunnel

# 3. View the aggregated organization improvement backlog (hotspot repos, recurring rules, promotion candidates)
retrospect insight org-report --org gosuda --dir corp/retrospect-insights --format markdown

# 4. Promote a proven member rule into gosuda/ (requires git ws-pr review under gosuda/OWNERS)
retrospect insight promote --dir corp/retrospect-insights \
  --from-user <github-login> --to-user gosuda \
  --from trait:go#<card-id>
retrospect insight sync --dir corp/retrospect-insights \
  --user gosuda --scope global \
  --target .agents/rules/gosuda-judgment.md

# 5. Retire a rule from prompts once codified in capy, guard-git.sh, or Go tests
retrospect insight mechanize --dir corp/retrospect-insights \
  --user gosuda --ref <scope>:<topic>#<id> --by "<check-or-test-path>"
retrospect insight sync --dir corp/retrospect-insights \
  --user gosuda --scope global \
  --target .agents/rules/gosuda-judgment.md
```
