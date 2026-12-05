# Security policy

## Reporting a vulnerability

Do not open a public issue for a security problem.

Use GitHub's private vulnerability reporting: open the repository's
**Security** tab and choose **Report a vulnerability** (Security Advisories).
Include the affected version, a description, reproduction steps, and the impact
you believe it has. Never include real API keys or personal data.

The project owner will acknowledge and triage reports through that advisory.
No response-time guarantee is claimed here.

## Supported versions

Security fixes target the latest release line. Older versions may not receive
fixes.

## Scope

In scope: workspace containment bypasses, permission-engine bypasses, credential
leakage, command-injection through model-generated tool arguments, unsafe
recovery, and encryption defects.

Out of scope: anything requiring an already-compromised host or data directory,
Docker daemon misconfiguration, vulnerabilities in third-party providers, and
attacks that only work with `--auto-approve` against non-destructive operations
(that mode is an explicit user choice).

See [docs/security-audit-3.0.md](docs/security-audit-3.0.md) for the current
verified properties and residual risks.
