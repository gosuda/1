---
user: gosuda
scope: taste
topic: execution
---

## [finish-authorized-scope-without-nudges] Carry authorized implementation through verification without mid-task nudges

- **Rule**: When implementation scope is authorized, complete the remaining wiring and verification in one run instead of pausing after a partial draft to ask whether to continue.
- **Rejected**: Stopping mid-implementation after drafting types or ADRs and forcing the operator to reply '진행해' for already-requested work.
- **Trigger**: Executing an approved multi-step implementation or refactoring request.
- **State**: active
- **Applied-At**: 2027-01-01T07:39:51Z
- **Watch**: "그대로* 진행*", "진행해"
- **Evidence**:
  - `project=relaydns source=codex session=01a08173-4a72-7f33-b09f-486926f7bd1b turn=01a08198-d5a2-7203-a7ad-d7ad732b8a6b event=item-21`
  - `project=relaydns source=codex session=01a076f7-0be4-7652-b67f-92e804e26fff turn=01a07709-b28c-7c93-9b1a-49787e74d397 event=item-18`
