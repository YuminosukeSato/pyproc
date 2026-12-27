# Call an existing Python function from Go

This opt-in preview works with the Go package and Python wheel from the same checkout. The released 0.1.0 wheel lacks this entry point. Keep the existing Python project and its virtual environment unchanged. Choose a separate directory for the worker wheel and its locked runtime dependencies. The worker runs trusted code with the privileges of its OS user.

## Try the working example

The [example](../../examples/functions/count.go) calls an ordinary synchronous Python function, `counts.echo(value)`. It uses string input and output. The Go application uses nonnegative int64 counts. Run these commands on a Unix host from the checkout, with Go 1.26 and uv.

```bash
uv sync --project worker/python --python 3.12 --locked --no-dev
export PATH="$PWD/worker/python/.venv/bin:$PATH"
go test -race -count=1 ./pkg/functions ./pkg/pyproctest ./examples/functions
go generate ./examples/functions
git diff --exit-code -- examples/functions/count_gen.go examples/functions/price_gen.go
```

The tests create their own application in a temporary directory. The [comparison tests](../../examples/functions/count_test.go) check Python's result before conversion, compare both Go paths after conversion, and count executions on failure. The generator leaves the hand-written converters in place.

The [price example](../../examples/functions/price.go) uses an existing [package with a relative import](../../examples/functions/testdata/shop/pricing.py). With price 1000.0, omitting the discount uses Python's default and returns 900.0. Explicit 0.0 returns 1000.0 and explicit 0.2 returns 800.0. The [test](../../examples/functions/price_test.go) checks all three against Python alone, the direct Go binding and the generated wrapper.

## Register and call

1. Select `Options.Root` as the trusted import root. Choose `Options.Python` to point at the application's interpreter. Set `Options.Runtime` to a separate directory containing the worker package and dependencies. If omitted, the interpreter must already provide them. No automatic installation occurs. Put the system temporary directory outside the application and keep the Unix socket path short.
2. Define each callable with `functions.New[In, Out]("module.function")`. Only synchronous functions defined at module scope under this root are supported. Use ordinary packages with an `__init__.py`, or single modules. Every parameter needs a Go field. A non-struct input binds one positional parameter. A zero-field struct binds a function with no parameters.
3. Use `functions.Open(ctx, options, definitions...)` once and close the client when finished. The context must span the workers' lifetime. Each worker validates its allowlist, signatures, available type hints and defaults before serving calls. No Python annotations are required. Imports can have side effects. Select trusted modules and keep their data directories separate.
4. Call `binding.Call(requestContext, client, input)` with a request deadline. The returned Go value is valid only on success. A canceled call may already have executed in Python. Avoid automatic retries of operations with side effects.

## Describe Python values in Go

| Go declaration | Meaning |
| --- | --- |
| `Price int64` with tag `py:"price,pos"` | Bind the matching positional parameter in declaration order |
| `Discount functions.Optional[int64]` with tag `py:"discount,optional,nullable"` | The zero value omits the argument. `functions.Null[int64]()` passes None. `functions.Some(int64(0))` passes zero |
| `bool`, `string`, explicit-width signed and unsigned integers, `float64` | Exact Python built-ins, valid Unicode, checked integer ranges and finite floats. An integer never fills a float slot |
| Struct, list, fixed array, map with string keys | Exact field names and recursive validation. A struct used as a single argument needs an enclosing input field |

The default key is the Go field name, including case. Use `py` tags to rename it. Mark only parameters with defaults as optional. Variadic functions, custom signatures, pointers, recursive exchange types, machine-sized integers, interfaces, byte slices (including `[]uint8`) and nil containers are unsupported. Convert business data to supported exchange types in Go.

## Convert only where types differ

Use `functions.Adapt` with `functions.Adapter[GoIn, PyIn, PyOut, GoOut]`. A different type requires an explicit converter. Identical types use the identity operation. Only the registered binding sees these rules. Python sees PyIn and PyOut. Go checks the received value against PyOut before invoking FromPython. The sample rejects noncanonical counts such as "042" by application choice.

Use `pyproctest.CheckConverter` with independent cases for each direction. A converter error is sanitized at the call boundary. Test the converter directly when diagnosing an application-specific rejection. Bump `Version` whenever a conversion rule changes. Generated code pins the function name, type layouts, exchange fields and adapter version. A digest cannot detect a logic change inside a converter or Python implementation. Keep fixed examples for both.

For generation, supply Go identifiers for the local binding, the wrapper and its argument and result types. Declare local aliases for composite or imported types. See the [generator](../../examples/functions/internal/gen/main.go). Regenerate and check in the generated file after contract changes.

## Handle failures

Use `errors.As` with `*functions.CallError` for the function, process-local request ID, stage, path, expected and actual types. `to_python` and `input` stop before Python execution. `execution`, `output` and `from_python` occur during or after execution. A transport failure or an unexpected response identity leaves the outcome uncertain. Use `MayHaveExecuted()` before considering a retry. PyProc never automatically replays the call. Application logs and side effects are the application's responsibility.

See [release checks](function-release.md) for offline verification and rollback.
