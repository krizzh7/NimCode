# Security

NimCode treats the model as untrusted input.

- Filesystem access is confined to the workspace with canonical path
  resolution (symlinks, traversal, nonexistent destinations, mount boundaries).
- Every tool argument is schema-validated before execution.
- Writes, shell commands, and Git writes require approval unless a policy
  allows them; destructive operations always require explicit approval.
- API keys come from the environment only and are redacted from logs,
  sessions, and errors.
- Session content can be encrypted with AES-GCM (opt-in); the key-location
  limitation is documented.
- Host shell execution is **not** a sandbox. Docker mode is the isolated
  option and is clearly labeled.

Report vulnerabilities privately through the repository's GitHub Security
Advisories. See [SECURITY.md](SECURITY.md) and
[docs/security-audit-3.0.md](docs/security-audit-3.0.md).
