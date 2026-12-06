# Shared workspace coordination

Integrated sessions work in one workspace. `internal/integration` provides
cooperative file reservations.

- Reserve a workspace-relative file before editing: `/integrate reserve <path>`.
- A reservation records the owning session, acquisition time, lease expiry
  (default 10 minutes, maximum 1 hour), and an optional content hash.
- Conflicts are explicit:
  - Another session owns the file → refused.
  - The file changed since it was reserved (hash mismatch) → refused; re-read.
  - No reservation → the write check is refused.
- Reservations expire and are reclaimed; `ReleaseAll` runs on leave and on app
  close. Activity is recorded in the shared feed.
- Paths must remain workspace-relative; absolute paths and `..` escapes are
  rejected.

Commands: `/integrate reserve|release|files`, `/integrate view`.

Limitations: reservations coordinate cooperating NimCode sessions only; they
are not OS-level locks against other programs. Overlapping edits are prevented
from being silent, but automatic three-way merge is not implemented: the
original file and each edit should be preserved via Git/checkpoints, and the
conflict resolved by a human.
