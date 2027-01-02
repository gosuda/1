---
user: gosuda
scope: global
topic: architecture
---

## [delete-passthrough-wrappers] Delete stateless pass-through wrappers and uncalled helpers

- **Impact**: maintainability
- **Rule**: Keep behavior on the single component that owns the state and delete pass-through wrappers, trivial forwarding helpers, and uncalled planning APIs directly at their call sites.
- **Rejected**: Mechanical package splits or refactors that leave stateless forwarding functions (such as canonicalIdentityPart, mustTransportOf, or StringOrDefault) scattered across layers.
- **Trigger**: Splitting packages, narrowing module interfaces, or refactoring helpers across callers.
- **Verify**: Inspect every new exported helper or wrapper in the diff and confirm it owns state or enforces an external boundary rather than forwarding unchanged arguments.
- **State**: active
- **Applied-At**: 2027-01-01T07:39:51Z
- **Watch**: "래퍼* 없애*", "불필요* 래퍼*", "wrapper* delete*"
- **Evidence**:
  - `project=github.com/gosuda/portal-tunnel source=codex session=01a106d8-2a85-7a73-84be-34be220b20e6 turn=01a10717-72ef-7400-b060-180d4eec0c9e event=item-22`
  - `project=github.com/gosuda/portal-tunnel source=codex session=01a1b8d3-43aa-7f81-a0f9-fb46102ed455 turn=01a1b911-dfcc-7be3-bfec-bd4c058beafe event=item-139`
  - `project=github.com/gosuda/portal-tunnel source=codex session=01a1b8d3-43aa-7f81-a0f9-fb46102ed455 turn=01a1b8e1-7e32-7133-96ee-5da52793d994 event=item-33`
  - `project=bitcoin-rs source=codex session=01a11f80-ad39-7151-8489-ef431fe1b22f turn=01a120fe-9684-7bf0-9dd3-122e71dbbd39 event=item-62`

## [external-compat-internal-cutover] Preserve external wire compatibility while cutting internal shims

- **Impact**: correctness
- **Rule**: Protect deployed client, SDK, and peer protocol interoperability at external boundaries, while replacing internal signatures in one cut without keeping internal compatibility shims that have zero external consumers.
- **Rejected**: Adding dead internal compatibility shims (like NewHTTPRoutes with no external callers) or breaking live older SDK/discovery peers when an existing protocol version can accept them.
- **Trigger**: Modifying internal package APIs versus changing external wire, discovery, or SDK-relay protocol contracts.
- **Verify**: Trace external wire/SDK decoders for backward-version acceptance and grep internal shims to confirm zero dead internal compatibility wrappers remain.
- **State**: active
- **Applied-At**: 2027-01-01T07:39:51Z
- **Watch**: "구버전* 호환*", "하위호환*", "외부* 의존성*"
- **Evidence**:
  - `project=relaydns source=codex session=019fbd69-35d7-7a93-ae73-aa5eb02e125c turn=019fbdff-22d4-7121-ab8e-eebf81d05294 event=item-53`
  - `project=relaydns source=codex session=019fe0ea-d0dc-74f2-8131-6f5d1db557f5 turn=019fe0ee-7518-7621-9638-6e90c5f25028 event=item-177`
  - `project=github.com/gosuda/portal-tunnel source=codex session=01a1e462-feac-77a2-94c4-03867beae29a turn=01a1e487-55cf-79d3-8a97-5107b8c968bc event=item-47`
  - `project=github.com/gosuda/portal-tunnel source=codex session=01a1eec2-c3c6-7ff2-8fb6-b53ee94dea92 turn=01a1eed3-2d23-7460-988b-7cdc9b491f06 event=item-27`

## [justify-complexity-cost] Reject optimizations or subsystems whose concept cost exceeds payoff

- **Impact**: maintainability
- **Rule**: Evaluate every new mechanism, fallback tier, or optimization by the net concepts it adds to the codebase, and cut designs whose source complexity outweighs their concrete operational gain.
- **Rejected**: Shipping multi-branch fallbacks or new structural machinery without checking whether the added source complexity is justified.
- **Trigger**: Introducing performance optimizations, fallback layers, or new cross-cutting mechanisms.
- **Verify**: Compare the caller and failure surface with and without the added mechanism and require measured or concrete operational proof justifying new state branches.
- **State**: active
- **Applied-At**: 2027-01-01T07:39:51Z
- **Watch**: "복잡해진*", "소스* 복잡도*", "복잡* 단순*"
- **Evidence**:
  - `project=mpc_node source=omp session=01a2b833-6fba-722b-aa45-658612ffdf65 turn=eeecf65c event=eeecf65c`
  - `project=mpc_node source=codex session=01a2b1d9-d068-7241-8966-c8932a690441 turn=01a2b81b-e03d-7ee0-a5c4-ad552894b423 event=01a2b81b-e0b5-77b0-b24e-d503dae8c2e7`
