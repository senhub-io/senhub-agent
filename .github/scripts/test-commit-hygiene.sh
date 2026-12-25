#!/usr/bin/env bash
# Self-test for the pattern that screens author-attribution trailers.
# Fixtures are base64-encoded so this file does not carry the lines it rejects.
set -euo pipefail

cd "$(dirname "$0")/../.."

re=$(base64 -d < .github/scripts/attribution-pattern.b64)
if [ -z "$re" ]; then
  echo "FAIL: pattern failed to load"
  exit 1
fi

must_match=(
  "UGFnZSB0ZXh0IHdyaXR0ZW4gYnkgR0xNIGZyb20gdGhvc2UgZXhjZXJwdHMu"
  "Q28tQXV0aG9yZWQtQnk6IENsYXVkZSBPcHVzIDQuOCA8bm9yZXBseUBhbnRocm9waWMuY29tPg=="
  "R2VuZXJhdGVkIHdpdGggQ2xhdWRlIENvZGU="
  "Q28tYXV0aG9yZWQtYnk6IE1pc3RyYWw="
  "Q28tYXV0aG9yZWQtYnk6IGRldiA8bm9yZXBseUBhbnRocm9waWMuY29tPg=="
)

must_miss=(
  "ZG9jczogYWRkIGEgUFJURyBndWlkZSBhbmQgZ3JvdXAgdGhlIG1lbnUgYnkgdGFzaw=="
  "Zml4KHNhbml0aXplKTogbGlmdCBpbnQzMiBjYXAgb24gYnl0ZSBjb3VudGVycw=="
  "VGhlIFBSVEcgcGFnZSB3YXMgcmV2aWV3ZWQgYnkgdGhlIG1haW50YWluZXIgYnkgZGVmYXVsdA=="
  "ZG9jczogcmVmYWN0b3IgZHJhZnRlZCBieSB0aGUgdGVhbSBmb3IgY2xhcml0eQ=="
  "Q28tYXV0aG9yZWQtYnk6IEplYW4gRHVwb250IDxqZWFuQGV4YW1wbGUuY29tPg=="
)

rc=0

for b in "${must_match[@]}"; do
  s=$(printf '%s' "$b" | base64 -d)
  if ! printf '%s' "$s" | grep -iqE "$re"; then
    echo "FAIL: pattern missed a line it must reject"
    rc=1
  fi
done

for b in "${must_miss[@]}"; do
  s=$(printf '%s' "$b" | base64 -d)
  if printf '%s' "$s" | grep -iqE "$re"; then
    echo "FAIL: pattern rejected an ordinary line"
    rc=1
  fi
done

if [ "$rc" -eq 0 ]; then
  echo "commit-hygiene self-test passed"
fi

exit $rc
