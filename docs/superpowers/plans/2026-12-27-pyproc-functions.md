# PyProc strict function calls Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Call existing, trusted, synchronous Python functions without editing the Python project. Make Go authoritative for both application and exchange types.

**Architecture:** Keep the existing worker pool and legacy API. Start the installed worker from a private bootstrap and bind an allowlist of Go contracts before listening. Direct calls, optional generic adapters and generated functions share one execution path.

**Tech Stack:** Go 1.26, CPython 3.9–3.15, UDS, JSON, pytest, GitHub Actions.

**Spec:** [2026-12-27 PyProc v1 release roadmap](../specs/2026-12-27-pyproc-v1-release-roadmap-design.md)

## Global Constraints

- Use #118 at 4ea5d34, which includes #115, #116 and #117. Test the independent #119 → #120 merge separately. Preserve the existing API snapshot and do not edit those PRs.
- Keep application source, tests, dependencies and lockfiles read-only. No runtime network installs, unrestricted dispatch, implicit conversion, input logging, blind retries or reliance on Python annotations for runtime checks.
- Keep compatibility with existing callers and wheels. Activation of the new API requires the matching worker. Use a new package and avoid changing the existing wire framing.
- Public operations are confined to a feature branch and draft PR. No merges, tags, registry changes, releases or deployment. Do not treat CI as production evidence.

## Review Focus

- Verify registry artifacts by digest and reject a missing, yanked or differently versioned wheel.
- Detect incomplete replay and explicitly account for lost responses. Rehearsal evidence is separate from publishing.
- Preserve missing, null, false, zero, int64 and uint64 endpoints, and float64 values like 1.0.
- Reject modules outside the allowlist, incompatible signatures and stale generated calls before invoking a target.
- Keep conversion failures on the correct side of dispatch. Never silently retry.

---

### Task 1: Distribution preflight and migration

**Files:** `scripts/check_distribution.py`, `scripts/test_check_distribution.py`, `docs/guides/function-release.md`.
**Interfaces:** `check(metadata, version, files)` rejects incomplete registry records. No publishing credentials.

- [ ] Red. Test absent 0.2.0, mismatched filename/digest, yanked file and a valid distribution with `python -m unittest discover -s scripts -p test_check_distribution.py`. Expect a missing check.
- [ ] Green. Verify wheel and sdist metadata from the exact PyPI release, optionally compare local artifacts. Run those tests and check the real baseline. Document the publisher fields and observed drift.
- [ ] Commit `release: verify worker artifacts and document the migration gate`.

### Task 2: Preserve performance and recovery evidence

**Files:** `bench/inference/` replay diagnostics and tests, `docs/guides/function-release.md`.
**Interfaces:** Read #116's actual result and scheduling formats. Keep invalid runs available for investigation.

- [ ] Red. Add a missing-response case with an ID and a rejection case for duplicate or mismatched IDs. Run `go test ./bench/inference` or the equivalent Python unit test for the diagnostic.
- [ ] Green. Preserve the failure stage and ID, distinguish dispatch and response failures and report every missing or repeated ID. Retain #117’s recovery procedure and smoke checks. Record the dedicated 8/16 vCPU, six-hour and live rollback requirements separately.
- [ ] Commit `bench: reconcile scheduled and completed inference requests`.

### Task 3: Strict exchange specification and Python registration

**Files:** `pkg/functions/schema*.go`, `worker/python/pyproc_worker/functions.py`, adjacent tests.
**Interfaces:** Go `schemaFor(reflect.Type) (schema,error)`, `encodeValue(any) ([]byte,error)`, `decodeValue([]byte,any) error`. Python `load_registry(path)`, `serve(path)`. These two independent ends implement one format.

- [ ] Red. Exercise explicit-width numbers, overflow, bool/int, float 1.0, non-finite numbers, duplicate names, unknown/missing keys, recursion, fixed arrays, nested maps, invalid text, optional/nullable fields. Run `go test ./pkg/functions -run 'Schema|Value'` and `python -m pytest worker/python/tests/test_functions.py`.
- [ ] Green. Derive strict schemas, validate recursively, bind signatures and defaults, detect invalid hints and reject unsupported functions. Check arguments before calling and results before returning. Return sanitized, structured failures. Repeat both tests.
- [ ] Commit `feat: validate function contracts in Go and Python`.

Schema format. A type has `kind` (bool, string, int8/16/32/64, uint8/16/32/64, float64, struct, list, array, map), optional `elem`, array `length`, and ordered `fields`. Each field has `name`, `type` and optional booleans `positional`, `optional`, `nullable`. Go field tags use `py:"price,pos"`, `py:"discount,optional"` and `py:"note,nullable"`. A top-level struct binds named parameters unless marked pos, a non-struct binds one positional argument. Manifest fields are `version:1`, `root`, `functions` with entries `name` (module.function), `id`, `input` and `output`. The fixed worker method `pyproc_invoke` takes `name`, `id`, `request_id` (per invocation), `payload` (strict JSON text). Return `{"request_id":1,"id":"…","payload":"…"}` or `{"request_id":1,"id":"…","error":{"stage":"input|output|execution|contract","path":"…","expected":"…","actual":"…"}}`.

### Task 4: Launch and call unmodified Python

**Files:** `pkg/functions/client.go`, `pkg/functions/function.go`, tests and fixtures.
**Interfaces:** `New[In,Out](name string) (*Function[In,Out],error)`, `Open(ctx context.Context, options Options, defs ...Definition) (*Client,error)`, `Function.Call(ctx, caller, input)`, `Client.Close()`.

- [ ] Red. Test module imports, allowlist, read-only project, old worker rejection, missing arguments, error redaction, response identity, cancellations and cleanup. Run `go test -race ./pkg/functions`.
- [ ] Green. Use an owner-only workspace with generated launcher + manifest. Import the worker separately from the user module. Use a private pool, no public-surface changes. Verify Go/Python calls in-process tests through a real interpreter plus CI Unix socket tests.
- [ ] Commit `feat: run existing Python functions with a managed pool`.

### Task 5: Explicit Go converters and test harness

**Files:** `pkg/functions/adapter.go`, `pkg/pyproctest/`, tests.
**Interfaces:** `Converter[From,To]`, `Adapter[GoIn,PyIn,PyOut,GoOut]`, `Adapt`, `pyproctest.CheckConverter`.

- [ ] Red. Assert 42 ↔ "42", reject -1, "042", "42.0", values above int64, nil adapters on different types and the wrong direction at compile time. Assert zero sends before a failed input conversion and one after failed output conversion.
- [ ] Green. Register converters per function. Use typed results and errors with stage and request identity. Run `go test -race ./pkg/functions ./pkg/pyproctest` and bounded fuzzing of reversible conversions. Test independently in each direction.
- [ ] Commit `feat: support typed conversions and standalone tests`.

### Task 6: Optional generated Go calls

**Files:** `pkg/functions/generate.go`, tests, `examples/functions/`, `docs/guides/functions.md`.
**Interfaces:** Generate a typed Go function wrapping a declared function, with a pinned contract identity, using go/format. Keep adapters out of generated code.

- [ ] Red. Compile a generated example and reject a renamed field, stale binding, wrong adapter version or unsafe identifier. Require deterministic output.
- [ ] Green. Run `go generate ./examples/functions` twice and compare. Verify python-direct / exchange and Go-direct / generated results separately, including converted values.
- [ ] Commit `feat: generate checked Go wrappers for existing bindings`.

### Task 7: Verify installed packages and compatibility

**Files:** `integration/` or `pkg/functions/` contract tests, release guidance, reproducible verification scripts.
**Interfaces:** Keep the baseline migration suite compatible with old Go and worker versions. Include installed-wheel checks in the supported interpreter jobs when supported by the CI configuration.

- [ ] Run Go formatting, vet, race tests, Python format, lint, type checking, package build and isolated wheel tests. Exercise an unchanged module and conversion with an offline project. Record every unsupported local check and use Linux CI for Unix sockets.
- [ ] Verify the merge tree with #120, review the whole branch, fix any important findings with a failing regression test first. Push only the feature branch. Confirm CI state on the latest draft revision.
- [ ] Retain independent security review, live rollback, dedicated comparison trials and post-publication installation as release requirements. No automatic release.

