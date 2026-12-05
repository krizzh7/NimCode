# Architecture

NimCode is layered so that policy is independent of presentation:

```
cmd/nimcode → internal/cli → internal/app → {agent, orchestra, verify, tui}
                                   │
        ┌──────────────┬───────────┼────────────┬──────────────┐
     provider        tools     sessions       context        gitx
        │              │
 provider/openai   workspace + sandbox + permissions + recovery
```

- `agent` owns the model/tool loop and never bypasses the permission engine.
- `orchestra` runs specialist stages sequentially with per-stage models,
  modes, step budgets, and token budgets.
- `verify` executes real test commands, parses failures, attributes them, and
  repairs within strict limits and recovery checkpoints.
- `review` grounds every finding in the actual diff (and validates model
  findings against real file contents).
- `context` indexes the workspace incrementally and exposes dependency and
  impact analysis.
- `memory` stores project knowledge behind a trust gate.
- `tui` renders immutable agent events; it never decides policy.

Full details: [docs/architecture.md](docs/architecture.md). Security model:
[docs/security.md](docs/security.md) and
[docs/security-audit-3.0.md](docs/security-audit-3.0.md).
