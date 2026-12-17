# OpenAI Responses bindings

[pin](pin) records the exact [upstream](https://github.com/openai/openai-openapi)
commit and SHA-256 of `openapi.yaml`. The [generator](../../internal/openaiapi/generate.sh)
pins `oapi-codegen`, selects `createResponse` and excludes unrelated webhook
routes whose aliases would otherwise reference pruned schemas.

From the module root, run `make openai-check` to verify the vendored digest
and reproduce `types.gen.go`. CI does this on Linux. No request goes to the
model service. Go may need to download the pinned generator on the first run.

To evaluate an upstream revision, use its full lowercase commit hash.

```sh
make openai-check OPENAI_REV="$revision"
```

The check fetches the schema from the upstream commit, prints its digest,
regenerates bindings and runs the provider and runner tests in a temporary
copy. It includes local adapter changes so you can resolve a breaking change
and repeat the check. It leaves the checkout alone.

Review the upstream change and verify the digest independently. To apply it,
start with a clean schema, pin and generated file. Use the same revision.

```sh
make openai-update OPENAI_REV="$revision" OPENAI_SHA256="$digest"
git diff -- third_party/openai-openapi internal/openaiapi
make test check build
```

The update repeats the checks and copies those three files back only after
they pass. Review the diff, add wire tests for new behavior and check the
embedded host before releasing core. This workflow never changes the model
catalog, signs in, commits or publishes.
