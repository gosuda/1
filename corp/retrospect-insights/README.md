# GoSuda Engineering Feedback Loop (`//corp/retrospect-insights`)

Internal-only (`//corp/*`, never exported to public mirrors) hub for reducing AI steering turns across `gosuda` projects via [`AgentRetrospect`](https://github.com/gosuda/AgentRetrospect).

## Privacy Boundary (Option B)

- **1st-stage raw transcripts (`Pebble`) stay 100% local** on each member's workstation (`RETROSPECT_HOME/pebble`). Raw chat text, local filesystem paths, and session logs never enter Git.
- **2nd-stage distilled cards & anonymized steering counts live here**:
  - `gosuda/`: Shared organization engineering rules (`set require-review`). Compiled active rules are synced to `.agents/rules/gosuda-judgment.md` so every `gosuda/0` workspace gets them with zero setup.
  - `<github-login>/`: Member-owned judgment cards and privacy-safe steering telemetry (`<github-login>/OWNERS` grants immediate self-service `git ws-land`).

## Quick Workflow

```bash
# 1. Bootstrap your member directory and sync (gosuda + your handle) rules locally
bash .agents/scripts/retrospect-sync.sh

# 2. Export privacy-safe steering counts (requests/session, turn buckets, rule recurrence)
bash .agents/scripts/retrospect-sync.sh --telemetry 2027-w01

# 3. View the aggregated organization improvement backlog (hotspot repos, recurring rules, promotion candidates)
retrospect insight org-report --org gosuda --dir corp/retrospect-insights --format markdown

# 4. Promote a proven member rule into gosuda/ (requires git ws-pr review under gosuda/OWNERS)
retrospect insight promote --dir corp/retrospect-insights \
  --from-user <github-login> --to-user gosuda \
  --from trait:go#<card-id>
retrospect insight sync --dir corp/retrospect-insights \
  --user gosuda --scope taste,trait \
  --target .agents/rules/gosuda-judgment.md

# 5. Retire a rule from prompts once codified in capy, guard-git.sh, or Go tests
retrospect insight mechanize --dir corp/retrospect-insights \
  --user gosuda --ref <scope>:<topic>#<id> --by "<check-or-test-path>"
retrospect insight sync --dir corp/retrospect-insights \
  --user gosuda --scope taste,trait \
  --target .agents/rules/gosuda-judgment.md
```
