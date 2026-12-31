#!/usr/bin/env bash
# Checks the template the way users get it: copy it, seed one entity,
# run `apso generate`, then vet and test the result. The bare template does
# not compile on its own (models.All and the swag docs package are generated),
# so a plain `go test ./...` here always fails.
# Run locally: bash scripts/check.sh   (APSO_CLI_BIN=<cli>/bin/run for an unreleased CLI)
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
APSO="${APSO_CLI_BIN:-npx -y @apso/cli@latest}"
export APSO_INTERNAL=1

# The guidance-file checks read git, so they run on the checkout itself.
(cd "$ROOT" && go test -tags templatecheck ./internal/agentdocs/)

# The storage test copies the checkout itself. It skips in the copy below,
# because that copy has an entity.
(cd "$ROOT" && go test -count=1 ./internal/storagecheck/ ./extensions/storage/)

tar -C "$ROOT" --exclude=.git -cf - . | tar -C "$WORK" -xf -
cd "$WORK"

node -e '
  const fs = require("fs");
  const rc = JSON.parse(fs.readFileSync(".apsorc", "utf8"));
  rc.entities = [{ name: "SmokeWidget", created_at: true, updated_at: true,
    fields: [{ name: "label", type: "text" }, { name: "count", type: "integer", nullable: true }] }];
  fs.writeFileSync(".apsorc", JSON.stringify(rc, null, 2) + "\n");
'
$APSO generate

# One dropped connection to proxy.golang.org fails a bare go mod tidy.
for attempt in 1 2 3; do
  go mod tidy && break
  [ "$attempt" -lt 3 ] || { echo "FAIL: go mod tidy"; exit 1; }
  sleep $((attempt * 10))
done
go run github.com/swaggo/swag/cmd/swag@latest init -g cmd/main.go -o docs

go vet ./...
go test ./...
echo "PASS: scaffolded template vets and tests clean"
