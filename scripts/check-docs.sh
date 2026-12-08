#!/usr/bin/env sh
# Validate that required documentation exists and relative links resolve.
set -eu
cd "$(dirname "$0")/.."

required="README.md README_SHORT.md README_DEVELOPER.md README_ARCHITECTURE.md README_SECURITY.md CONTRIBUTING.md SECURITY.md SUPPORT.md CHANGELOG.md LICENSE docs/architecture.md docs/security.md docs/integration-testing.md docs/release-readiness-3.1.md docs/first-install.md docs/sharing-nimcode.md docs/releasing.md docs/provider-setup.md docs/licensing.md docs/configuration.md docs/troubleshooting.md docs/roadmap.md docs/context-continuity.md docs/session-memory.md docs/context-compaction.md docs/session-management.md docs/session-integration.md docs/multi-agent-workflows.md docs/shared-workspace.md docs/session-integration-implementation-report.md docs/tui.md"
bad=0
for f in $required; do
  if [ ! -f "$f" ]; then
    echo "missing required document: $f"
    bad=1
  fi
done

# Check relative Markdown links in the top-level documents.
for md in README.md README_SHORT.md README_DEVELOPER.md CONTRIBUTING.md SECURITY.md SUPPORT.md; do
  [ -f "$md" ] || continue
  links=$(grep -oE '\]\([^)#]+' "$md" | sed 's/^](//' || true)
  for link in $links; do
    case "$link" in
      http*|mailto:*|"") continue ;;
    esac
    if [ ! -e "$link" ]; then
      echo "broken relative link in $md: $link"
      bad=1
    fi
  done
done

if [ "$bad" -ne 0 ]; then
  exit 1
fi
echo "documentation checks passed"
