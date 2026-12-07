# Go Engineering Standards — KarpLens

Authoritative, production-grade Go engineering checklist for `karplens`. Grounded in the [Uber Go Style Guide](https://github.com/uber-go/guide), [Google Go Style Guide](https://google.github.io/styleguide/go/), [Go Code Review Comments](https://go.dev/wiki/CodeReviewComments), and Kubernetes `client-go` / `kubectl` plugin best practices.

---

## 1. API Design & Architecture (Uber Go Style)

- **Accept interfaces, return concrete structs.** Define small, consumer-side interfaces (1–3 methods) where needed for testability; return concrete types from constructors so callers retain full access to methods and fields.
- **Configurable constructors.** Use explicit `Options` structs or functional options (`type Option func(*Client)`) when a constructor has optional parameters or >3 arguments.
- **Zero-value usability.** Design structs so their zero value is valid and safe to use whenever practical (e.g., `bytes.Buffer`, `sync.Mutex`).
- **Avoid `init()`.** Perform all setup explicitly in `main()` or constructors so initialization order, error handling, and testing remain deterministic.
- **Never embed mutexes in exported structs.** Always use an unexported field (`mu sync.Mutex` or `mu sync.RWMutex`) so lock methods are not leaked into the public API.
- **Immediate `defer` cleanup.** Call `defer f.Close()`, `defer cancel()`, or `defer mu.Unlock()` on the line immediately after acquiring the resource or checking the acquisition error.

## 2. Context, Concurrency & Performance

- **`context.Context` is always the first parameter.** Signature: `func Foo(ctx context.Context, ...)`. Never store a `context.Context` inside a struct.
- **Preallocate slices and maps when capacity is known.** Use `make([]T, 0, len(in))` and `make(map[K]V, len(in))` in hot paths and list transformations to avoid repeated reallocations.
- **Bound all goroutines.** Every goroutine must have a clear cancellation path via `ctx.Done()` or channel closure and a deterministic wait (`sync.WaitGroup` or `errgroup.Group`).

## 3. Error Handling (Uber & Google Go Style)

- **Handle errors once.** Either log/display an error OR return it — never both. Double-handling duplicates noise and obscures the root cause.
- **Wrap errors intentionally (`%w` vs `%v`).**
  - Use `fmt.Errorf("fetch nodepool %q: %w", name, err)` when callers may inspect the underlying error with `errors.Is` / `errors.As`.
  - Use `%v` at package/API boundaries when you explicitly want to hide internal error types from callers.
- **Use sentinel and typed errors.** Export sentinel errors as `var ErrNotFound = errors.New(...)` and check them with `errors.Is` / `errors.As` — never compare `err.Error()` strings.
- **No capitalized or punctuated error strings.** Error messages must be lowercase and omit trailing punctuation (e.g., `"failed to list nodeclaims"`, not `"Failed to list NodeClaims."`).

## 4. Naming, Packages & Documentation (Google Go Style)

- **Concise, consistent receiver names.** Use 1–2 lowercase letters derived from the type (e.g., `c` for `Client`, `r` for `Renderer`). Never use `this`, `self`, or `me`. Do not mix pointer and value receivers on the same type.
- **Meaningful package names.** Use short, lowercase, singular nouns (`k8s`, `engine`, `render`, `model`). Never create catch-all packages named `util`, `common`, `helpers`, or `misc`.
- **Document every exported symbol.** Every exported type, function, method, constant, and variable must have a doc comment starting with the symbol's exact name (e.g., `// Analyze evaluates...`). Include a package-level doc comment on every package.

## 5. Kubernetes `client-go` & `kubectl` Plugin Standards

- **Strictly read-only RBAC.** `karplens` is an inspection/diagnostic tool. Only issue `get`, `list`, and `watch` calls — never `create`, `update`, `patch`, or `delete`.
- **Mandatory timeouts on all API calls.** Wrap every Kubernetes API call with `context.WithTimeout` (e.g., default 15s–30s, configurable via `--timeout`). Never pass `context.Background()` directly to `client-go` calls.
- **Tune `rest.Config` `QPS` and `Burst`.** Explicitly set `cfg.QPS` and `cfg.Burst` (e.g., `QPS: 20, Burst: 40`) to prevent default client-side throttling (`5 QPS / 10 Burst`) during multi-resource cluster snapshots while staying polite to the API server.
- **Use `dynamic.Interface` for CRDs.** Read Karpenter CRDs (`NodePool`, `NodeClaim`, `EC2NodeClass`) via `k8s.io/client-go/dynamic` and `unstructured.Unstructured` rather than importing full Karpenter controller repositories (avoids heavy transitive dependency trees and version lock-in).
- **Clean stream separation (`stdout` vs `stderr`).**
  - `stdout`: command output only (tables, JSON, YAML) so piping (`| jq`) always works.
  - `stderr`: errors, warnings, RBAC hints, and debug logs.
- **Deterministic sorting of list outputs.** Kubernetes API list order is not guaranteed. Always sort results deterministically (e.g., by `Namespace`, then `Name`, or `Timestamp` with `Name` tie-breaker) before rendering or returning.
- **Standard `kubectl` flags.** Support standard conventions:
  - `--kubeconfig` (path to kubeconfig)
  - `--context` (kubeconfig context override)
  - `-n`, `--namespace` (target namespace)
  - `-o`, `--output` (`text`, `json`, `wide`)
- **Standard POSIX / `kubectl` exit codes.**
  - `0`: success
  - `1`: runtime, API, RBAC, or cluster error
  - `2`: invalid CLI usage, flags, or arguments

## 6. Testing Standards

- **Table-driven tests with `t.Parallel()`.** Structure unit tests as slices of named test cases executed via `t.Run(tc.name, func(t *testing.T) { t.Parallel() ... })`.
- **Deterministic & race-free.** All tests must pass under `go test -race -count=2 ./...` with zero network or live-cluster dependencies (use fake `client-go` / fake `dynamic` clients and golden fixtures).
- **Test behavior, not implementation details.** Assert on public API outputs, error sentinels (`errors.Is`), and deterministic JSON/table rendering.

## 7. Pre-Commit Verification

Run the full quality gate before every commit:

```bash
make vet
make lint
make test
```

Linter rules are enforced via [.golangci.yml](../.golangci.yml).
