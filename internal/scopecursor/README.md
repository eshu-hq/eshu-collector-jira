# internal/scopecursor

Implements the additive host-owned scope cursor wire contract shared across
Eshu non-Git collector satellites.

## Contract

- `ExtractFromConfig` reads and strips `Request.Config["host_scope_cursor"]`
  without mutating caller maps and fails open to a full scan on malformed or
  out-of-bounds injected state.
- `ValidateUpdate`, `GuardMatch`, `BackstopDue`, and `NewMetadata` enforce the
  host wire bounds and config/digest guard invariants without echoing raw
  cursor values.
- `MarshalResult` and `Encode` serialize `collector.Result` with an optional
  top-level `"cursor"` object (refusing cursors on `retryable` and `terminal`
  results).
