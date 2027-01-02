---
user: gosuda
scope: trait
topic: go
---

## [no-local-gomod-replace] Keep committed go.mod free of local relative replace directives

- **Impact**: reliability
- **Rule**: Resolve sibling monorepo Go modules through the trunk root go.work and never commit local ../ replace directives inside a module's go.mod.
- **Rejected**: Committing replace x => ../y in a mirrored module go.mod, which breaks standalone mirror builds.
- **Trigger**: Editing go.mod or wiring sibling Go modules inside gosuda/0.
- **Verify**: Run capy check-replaces against the candidate tree to ensure zero committed go.mod files carry relative ../ or workstation replace paths.
- **State**: mechanized
- **Applied-At**: 2027-01-01T07:39:51Z
- **Watch**: "replace* 빼*", "go.work* 써*"
- **Enforced-By**: .github/scripts/capy check-replaces
- **Evidence**:
  - `project=github.com/gosuda/portal-tunnel source=codex session=01a106d8-2a85-7a73-84be-34be220b20e6 turn=01a10717-72ef-7400-b060-180d4eec0c9e event=item-22`
