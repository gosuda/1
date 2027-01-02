---
user: gosuda
scope: global
topic: verification
---

## [focused-repro-over-test-bloat] Verify reported runtime failures directly and prune padding tests

- **Impact**: verification
- **Rule**: Reproduce the exact runtime or deployment failure condition with a focused invariant test, and delete redundant generic or coverage-padding tests that do not guard a distinct fault.
- **Rejected**: Stopping at compilation or unit checks when a runtime environment symptom was reported, or leaving bloated generic file-level test suites behind after refactoring.
- **Trigger**: Fixing runtime bugs, reviewing deployment configs, or maintaining test suites.
- **Verify**: Confirm the added test exercises the exact runtime/config combination that failed (including orthogonal explicit-option vs. default-mode combinations) and fails without the fix.
- **State**: active
- **Applied-At**: 2027-01-01T07:39:51Z
- **Watch**: "테스트가* 과한*", "실제로* 재현*", "여전히* 남아*"
- **Evidence**:
  - `project=relaydns source=codex session=01a0906b-76c1-78e0-becb-2febcd70455c turn=01a09080-8da5-7470-a943-e8b81b31672d event=item-23`
  - `project=github.com/gosuda/portal-tunnel source=codex session=01a1d999-ab4a-73f1-a046-0bc9290d41ab turn=01a1dab3-80ef-7433-b6f2-59a4c9cfcd3c event=item-228`
