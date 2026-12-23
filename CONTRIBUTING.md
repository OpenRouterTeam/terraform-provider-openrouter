# Contributing to This Repository

Thank you for your interest in contributing to this repository. Please note that this repository contains generated code. As such, we do not accept direct changes or pull requests. Instead, we encourage you to follow the guidelines below to report issues and suggest improvements.

## How to Report Issues

If you encounter any bugs or have suggestions for improvements, please open an issue on GitHub. When reporting an issue, please provide as much detail as possible to help us reproduce the problem. This includes:

- A clear and descriptive title
- Steps to reproduce the issue
- Expected and actual behavior
- Any relevant logs, screenshots, or error messages
- Information about your environment (e.g., operating system, software versions)
    - For example can be collected using the `npx envinfo` command from your terminal if you have Node.js installed

## Issue Triage and Upstream Fixes

We will review and triage issues as quickly as possible. Our goal is to address bugs and incorporate improvements in the upstream source code. Fixes will be included in the next generation of the generated code.

## Running the Acceptance Tests

The provider ships with a live acceptance suite in `internal/acceptance/` that exercises every resource and data source against the real OpenRouter Management API. Live tests are gated behind `TF_ACC=1`, so normal `go test ./...` runs (and the offline PR CI) skip them; the httptest-backed stub tests in the same package still run.

### Required environment variables

- `OPENROUTER_MANAGEMENT_KEY` (required) — a Management API key (`sk-or-mgmt-...`) from a **dedicated test organization with $0 credits**. Management keys cannot spend on inference, and a zero-credit org makes any inference key minted during the tests unusable. Never run the suite against a production org.
- `OPENROUTER_BASE_URL` (optional) — an explicit override to point the provider and the sweeper at a staging API base URL. When unset, the provider defaults to the production API (`https://openrouter.ai/api/v1`).
- `OPENROUTER_PRIVATE_ENDPOINT_*` (optional) — the live `openrouter_private_endpoint` tests need an org with the private endpoints entitlement and each skips unless its workspace is set: `OPENROUTER_PRIVATE_ENDPOINT_WORKSPACE_ID` (a workspace holding a BYOK key) for the lifecycle test, `OPENROUTER_PRIVATE_ENDPOINT_NO_BYOK_WORKSPACE_ID` (one without) for the failed-activation test. The full variable list is documented at the top of `internal/acceptance/private_endpoint_live_test.go`.

### Running locally

```sh
export TF_ACC=1
export OPENROUTER_MANAGEMENT_KEY=sk-or-mgmt-...
go test ./internal/acceptance/... -v -parallel 4 -timeout 30m
```

Every test skips cleanly when `TF_ACC` is unset; with `TF_ACC=1` and no key, the suite fails fast in `PreCheck`.

### Provider routing against the local API

1. Start the local Management API.
2. Choose a disposable, non-HIPAA workspace with no saved routing configuration.
3. Enable provider routing and traffic splits for that workspace. Each feature requires separate access.
4. Export the local management key as `OPENROUTER_LOCAL_ROUTING_MANAGEMENT_KEY`.
5. In the example, set the API's loopback URL and the workspace UUID. Then run the test.

```sh
export OPENROUTER_LOCAL_ROUTING_API_URL='http://localhost:8793/api/v1'
export OPENROUTER_LOCAL_ROUTING_WORKSPACE_ID='550e8400-e29b-41d4-a716-446655440000'
go test ./internal/acceptance -run '^TestLocalProviderRoutingConfig$' -v -count=1
```

If the test model is absent from the local catalog, set `OPENROUTER_LOCAL_ROUTING_MODEL` to a permaslug in that catalog. Set `OPENROUTER_LOCAL_ROUTING_MODEL_PROVIDER` to the slug of a public provider that serves the model.

Leave `TF_ACC` and `OPENROUTER_MANAGEMENT_KEY` unset. The test accepts only loopback URLs and refuses to use a workspace with a saved configuration.

The test creates and updates a configuration, reads it through both data sources, and checks import. It also checks that Terraform can clear sections and that the API returns `404` after Terraform destroys the resource.

### Sweepers and fixture hygiene

All fixtures are named `tf-acc-<run-id>-<suffix>` and are destroyed by the testing framework at the end of each `TestCase`. A `TestMain` sweeper (`sweeper_test.go`) additionally lists the management collections before each run and deletes any leftover `tf-acc-*` resources from crashed or interrupted runs, so manual cleanup is almost never needed.

### Cost, rate limits, and quotas

- The suite creates and destroys real objects (workspaces, keys, guardrails, observability destinations). Management operations are free, but account caps apply — e.g. at most 5 observability destinations per type — which is why the suite runs with `-parallel 4`.
- Keep API rate limits in mind if you raise `-parallel`; the tests share one org.
- `openrouter_byok_key` is intentionally not covered: it requires a real third-party provider credential, which we do not store in CI.
- `data.openrouter_workspace_budgets` is intentionally not read: `GET /workspaces/{id}/budgets` returns 404 for a freshly created workspace with no budgets instead of the spec's 200-with-empty-list (Linear ENT-1742). Coverage will be restored once ENT-1742 is reproduced and resolved against the current deployed API.

### CI

`.github/workflows/ci.yaml` runs on every pull request targeting `main` and every push to `main`, without credentials: build, `go mod tidy -diff`, `gofmt` and `go vet` on everything except the generated SDK client (`internal/sdk`), `go test ./...` (unit and stub tests), an advisory `govulncheck -mode=binary` on the built provider, a CI step enforcing the Go 1.26.12 floor even if regeneration rewrites `go.mod`, `actionlint`, `terraform fmt` on `examples/`, and `goreleaser check`. The pull-request vulnerability check does not block; the release checks in `sdk_publish.yaml` do, and both report only a vulnerability the provider can reach: binary-mode `govulncheck` prints module-level advisories without failing. Speakeasy regen PRs are opened with the `openrouter-docs-sync` app token rather than `GITHUB_TOKEN`, so their pushes do trigger pull request workflows; `auto-merge-bot-prs.yaml` depends on that, since it merges on a `pull_request` `workflow_run`.

Pull requests from branches in this repository that change Speakeasy inputs (`.speakeasy/`: the spec, overlays, `gen.yaml`, `workflow.yaml`, patches) are regenerated in place by `.github/workflows/regenerate.yaml`. It runs `speakeasy run --skip-versioning` and `go generate ./...`, and if anything besides `gen.lock` changes, the `openrouter-docs-sync` app pushes a `chore: regenerate provider` commit to the branch. CI and the live acceptance suite then test the generated code before merge. Pull before pushing again. While the branch is still on `main`'s release, the regen also runs `speakeasy bump patch`, so merging the PR publishes a release through `sdk_publish.yaml`. If another PR releases first, merge `main` into your branch (taking either side of conflicts in generated files and `.speakeasy/gen.*`), and the next run regenerates on top with a fresh bump. Fork PRs are not regenerated, because they get no secrets. `.github/workflows/sdk_generation.yaml` generates their changes after merge, and it also picks up Speakeasy generator updates nightly.

Generation on `main` runs through Speakeasy's generation action (`speakeasy-api/sdk-generation-action`, `.github/workflows/sdk_generation.yaml`), with the `openrouter-docs-sync` app token so its regen PRs get CI. Pull requests are regenerated by the Speakeasy CLI instead (`regenerate.yaml`), because the action can't commit to a PR branch (#633). Both paths preserve Speakeasy custom code.

### Changing generated code

Fix generated output with the OpenAPI overlays (`.speakeasy/*-overlay.yaml`) and Speakeasy extensions where you can. When generated code itself has to change, edit the generated file directly and commit it. That's [Speakeasy custom code](https://www.speakeasy.com/docs/customize/code/custom-code/custom-code) (`persistentEdits` in `gen.yaml`): each regeneration does a 3-way merge that keeps your edit. Keep these edits to a few lines, and put the logic in a separate hand-written file in the same package, as `internal/provider/guardrail_model_ids.go` does. New hand-written resources go in their own files and are registered through `additionalResources` in `gen.yaml`.

Two rules make a custom edit survive. The pull request must change a `.speakeasy/` input as well, usually a comment in `speakeasy-modifications-overlay.yaml` saying why the generated code has to differ, so `regenerate.yaml` runs on the pull request itself and the regenerated commit can be checked for the edit; CI fails a pull request that changes generated Go listed in `gen.lock` without one, wherever it sits (`internal/provider/`, `internal/sdk/`, `internal/planmodifiers/`, `main.go`), plus any new Go file added under `internal/provider/` or `internal/sdk/`. The one exception is a declassification, where a file that was generated at the merge base is edited after its entry leaves `gen.lock`: the check prints those paths and passes, because a file usually stops being generated by becoming hand-written. Treat that as review-sensitive rather than routine. A missing lock entry does not establish that the file is now maintained by hand, and if it is still generated the edit is dropped by the next regeneration, so confirm the file is genuinely custom code before approving. And when the edit adds a hand-written helper whose only caller is the custom-code line, add a `//lint:file-ignore U1000 <reason>` directive to that file in the same pull request: generation lints the freshly generated tree before custom code is re-applied, so the helper is unused there and every regeneration fails at `Lint SDK` until the finding is scoped. `gen.yaml` cannot carry that explanation, because regeneration rewrites it.

Don't add new files under `.speakeasy/patches/`. Speakeasy's patch files are for repos without Git, and we standardize on custom code. To see every custom code edit, run `speakeasy patches view-diff files`, which lists each generated file that differs from Speakeasy's pristine output. `speakeasy patches view-diff file <path>` shows the diff for one file.

Bot-driven updates merge without a human approval through the `openrouter-docs-sync` GitHub App, which must be a bypass actor on the `main` rulesets (repository and organization). The app opens two kinds of PRs: spec PRs from the monorepo release flow (`sdk-bot/openapi-update-*`, which `regenerate.yaml` fills in), and regen PRs from `sdk_generation.yaml` (`speakeasy-sdk-regen-*`). `.github/workflows/auto-merge-bot-prs.yaml` merges either kind once `Regenerate`, `Build and test`, `Lint config` and `Generated code pairing` pass on its head, provided every push to the branch came from the app. It runs on `workflow_run`, so `main`'s copy of it runs, never the PR's. The merge goes through the REST merge endpoint because GitHub auto-merge never uses a ruleset bypass. Without the bypass, the merge fails with the rule violation and the PR needs a manual approval.

`.github/workflows/acceptance.yaml` runs the live suite nightly (01:30 UTC), on `workflow_dispatch`, and on every pull request from a branch in this repository. Fork and Dependabot PRs never receive the secret and are skipped. So are the app's bot PRs (`openrouter-docs-sync[bot]` on `sdk-bot/openapi-update-*` or `speakeasy-sdk-regen-*`): auto-merge doesn't wait for the live suite, and the release gate and nightly run cover what they land on `main`. To test one anyway, dispatch the workflow on its branch. A PR run first checks whether the PR changes Speakeasy inputs, using the same path filter as `regenerate.yaml` (keep the two in sync). If it does, the run waits for that commit's `Regenerate` check, up to 10 minutes for it to appear and 45 in all, and skips the live suite if Regenerate failed. Re-running a failed Regenerate does not re-trigger an Acceptance run that already skipped, so re-run Acceptance by hand afterwards. It then checks that the branch has not moved, and checks again once the job's turn in the concurrency group comes: when Regenerate pushes a regen commit, the run for the old commit exits early and the run for the regen commit tests the generated code. It uses the `acceptance-testing` environment's `OPENROUTER_MANAGEMENT_KEY` secret. Because PR runs execute the branch's code with that secret, anyone who can push a branch to this repository, including agent branches, can use the key. Treat push access as access to the test org. Environment protection (required reviewers or a deployment branch policy) is the place to narrow that. The `tf-acceptance` concurrency group (`cancel-in-progress: false`), shared with the release gate in `sdk_publish.yaml`, serializes every live run: the sweeper deletes all `tf-acc-*` resources, including a concurrent run's. The group sets `queue: max`, so runs wait in line rather than a newly queued PR run cancelling a pending release gate. The live job requests only the `contents: read` and `pull-requests: read` permissions, and the gate job only those plus `checks: read`. It validates that the management key secret is non-empty before running any tests, and never prints the key. The full test log is uploaded as a workflow artifact on every run (`if: always()`), and never contains Terraform state or the management key. Do not set `TF_LOG` or `TF_LOG_PROVIDER` in this workflow: provider debug logging would put full request and response bodies — including newly created secret material — into that artifact. The transport masks the `Authorization` header, masks bodies for the operations whose spec marks a value sensitive (`x-speakeasy-param-sensitive`), scrubs known sensitive config, plan and state values, and masks observability destination `config` objects structurally; but body masking is per-operation, so an operation with nothing marked in the spec is logged as sent, minus only the values the transport already knows are sensitive.

## Maintainers

See [MAINTAINING.md](MAINTAINING.md) for how to build, test, regenerate with the Speakeasy CLI and cut a release. Speakeasy agent skills live in `.agents/skills/`.

## Contact

If you have any questions or need further assistance, please feel free to reach out by opening an issue.

Thank you for your understanding and cooperation!

The Maintainers
