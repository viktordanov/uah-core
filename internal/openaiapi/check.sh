#!/bin/sh
# Run from the module root. The generator and wire tests always work on copies.
set -eu

fail() { echo "$*" >&2; exit 1; }

dir=third_party/openai-openapi
spec=$dir/openapi.yaml
pin=$dir/pin
types=internal/openaiapi/types.gen.go
read -r revision digest < "$pin"
mode=${1:-check}
candidate=${OPENAI_REV:-}

case "$mode" in
    check) ;;
    update) test -n "$candidate" && test -n "${OPENAI_SHA256:-}" ||
        fail 'Updating requires OPENAI_REV and OPENAI_SHA256' ;;
    *) fail 'Expected check or update' ;;
esac
if test -n "$candidate"; then
    revision=$candidate
    digest=${OPENAI_SHA256:-}
elif test -n "${OPENAI_SHA256:-}"; then
    fail 'Pass OPENAI_REV with OPENAI_SHA256'
fi
case "$revision" in *[!0-9a-f]*) fail 'Expected a full lowercase commit SHA' ;; esac
test "${#revision}" = 40 || fail 'Expected a full lowercase commit SHA'

work=$(mktemp -d "${TMPDIR:-/tmp}/openai-check.XXXXXXXX")
trap 'rm -rf "$work"' EXIT
cp -R go.mod go.sum cmd harness internal run third_party "$work/"
if test -n "$candidate"; then
    curl -fsS --proto '=https' --max-time 60 --max-filesize 16777216 \
        "https://raw.githubusercontent.com/openai/openai-openapi/$revision/openapi.yaml" \
        -o "$work/$spec"
fi
hash=$(shasum -a 256 "$work/$spec")
hash=${hash%% *}
echo "OPENAI_REV=$revision OPENAI_SHA256=$hash"
if test -z "$candidate" || test -n "$digest"; then
    test "$hash" = "$digest" || fail 'OpenAPI digest mismatch'
fi

(cd "$work" && GOWORK=off go generate ./internal/openaiapi)
if test -z "$candidate"; then
    cmp -s "$types" "$work/$types" || fail 'Generated types drifted. Run go generate ./internal/openaiapi and review the diff.'
    echo 'Pinned schema and generated types match.'
    exit 0
fi
git diff --no-index --shortstat "$types" "$work/$types" || test "$?" = 1
(cd "$work" && GOWORK=off go test -mod=readonly ./harness/llm/... ./cmd/internal/agentrunner)
test "$mode" = update || exit 0

git diff --quiet HEAD -- "$spec" "$pin" "$types" || fail 'Save local schema, pin and generated type changes first'
printf '%s %s\n' "$revision" "$hash" > "$work/$pin"
for file in "$spec" "$types" "$pin"; do
    cp "$work/$file" "$file"
done
echo 'Review the schema, pin and generated types with git diff before committing.'
