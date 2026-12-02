# Project Rules: Go Backend (replacing Laravel) + Next.js Frontend

## Context

We are rewriting an existing Laravel backend in Go. The Next.js frontend already exists and keeps working throughout the migration. The rewrite is incremental (strangler-fig style): Go endpoints replace Laravel endpoints one at a time, and the frontend's API contract must not break.

**Prime directive:** preserve the existing API contract (routes, request/response shapes, status codes, error format, auth behavior) unless explicitly told to change it. When unsure how Laravel behaved, read the Laravel code first and say what you found before writing Go.

## Repo layout

```
/backend            laravel legacy, being retired. Read-only reference unless told otherwise.
/backend-go        new Go service
/frontend          Next.js app
/api               OpenAPI spec (source of truth for the contract)
```

Go service layout (package-by-domain):

```
go-backend/
  cmd/
    api/main.go              API entrypoint, wiring only
    migrate/main.go          migration runner
    seed-admin/main.go       admin seeder
  internal/
    config/                  env parsing, validated at startup
    auth/                    token/session handling, auth middleware, throttling
    database/                DB pool, migration runner, and SQL migrations (migrations/)
    http/                    transport layer: router, shared API helpers (api/), route handlers (e.g. admin/)
    <domain>/                domain packages (e.g. user/, customer/, order/, kitchen/)
                               <domain>.go          core types, methods, sentinel errors
                               repository.go        data access (no net/http)
                               service.go           business logic when beyond CRUD (no net/http, no SQL)
  Makefile
```

Dependencies point inward: `http -> <domain> (service -> repository)`. Handlers never touch the DB directly (depend on consumer-side interfaces). Domain packages never import `net/http`.

## Go stack and conventions

- Go 1.23+ (use the latest stable). Standard library first; add a dependency only with a clear reason.
- Router: `net/http` ServeMux (method + path patterns) or `chi`. Do not introduce Gin/Echo/Fiber.
- DB: PostgreSQL or MySQL (match the existing Laravel DB; do NOT migrate the database engine as part of this rewrite). Use `sqlc` for queries and `pgx` (or `database/sql` + the MySQL driver). No ORM. No raw string-concatenated SQL.
- Migrations: `golang-migrate`. The existing Laravel schema is the baseline. Never edit or drop Laravel-owned tables/columns without explicit approval; make additive changes only while both backends run.
- Config: environment variables, parsed into a typed struct at startup; fail fast on missing values. No globals reading `os.Getenv` deep in the code.
- Logging: `log/slog`, structured JSON, with request ID. Never log secrets, tokens, passwords, or full PII.
- Validation: `go-playground/validator` on request DTOs at the HTTP boundary.
- Testing: standard `testing` + `testify` for assertions. Table-driven tests. Integration tests use `testcontainers-go` against a real DB, not mocks of the DB.

### Style rules

- Pass `context.Context` as the first parameter to anything that does I/O. Respect cancellation and timeouts.
- Return errors; never panic in request paths. Wrap with `fmt.Errorf("doing x: %w", err)`. Use `errors.Is/As`.
- Define sentinel/domain errors in each domain package (e.g. `ErrNotFound`, `ErrConflict`, `ErrUnauthorized`, ...) and map them to HTTP status consistently through shared error-mapping helpers, not ad-hoc per handler.
- Accept interfaces, return structs. Define interfaces where they are consumed (e.g. in handlers or services), not where they are implemented.
- Keep functions small and packages cohesive. No `util`/`common`/`helpers` packages.
- No `init()` side effects. No global mutable state. Dependency injection via constructors.
- Always set timeouts on `http.Server` and outbound HTTP clients.
- Use `gofmt`/`goimports` and `golangci-lint` (config in repo). Code must pass `go vet` and lint before it is considered done.
- Money: integers in minor units (or `shopspring/decimal`), never `float64`.
- Time: store UTC; use `time.Time`; serialize as RFC 3339.

## API contract rules

- `/api/openapi.yaml` is the source of truth. Update the spec in the same change as any endpoint change.
- Match Laravel's JSON conventions that the frontend relies on (field naming, e.g. `snake_case`; pagination envelope; validation error shape such as `{ "message": "...", "errors": { "field": ["..."] } }`). Check what the frontend actually consumes before "improving" anything.
- Consistent error response shape across all endpoints. Never leak internal error text or stack traces to clients.
- Pagination, filtering, and sorting must reproduce Laravel's current behavior (including defaults and max page size).
- Use correct status codes (201 on create, 204 on empty success, 422 for validation if that's what Laravel returned, etc.). Preserve existing behavior over textbook purity.
- Version breaking changes (`/api/v2/...`); do not silently alter v1.

## Migrating from Laravel: how to work

For each endpoint/feature being ported:

1. Locate the Laravel route, controller, form request, policy/middleware, model/scopes, resource/transformer, and any jobs/events/observers it triggers.
2. Summarize the observable behavior (inputs, validation, auth, side effects, response shape, edge cases) before coding.
3. Implement in Go (HTTP handler -> domain package service/repository), with tests that assert parity with the Laravel behavior.
4. Add or update the OpenAPI entry.
5. Note anything hidden that is easy to miss: model events/observers, global scopes, soft deletes (`deleted_at`), accessors/mutators, mass-assignment rules, `Carbon` timezone handling, queued jobs, scheduled commands, mail/notifications, cache tags.

Laravel-specific gotchas to handle deliberately:

- **Soft deletes:** queries must filter `deleted_at IS NULL` where Eloquent did so implicitly.
- **Timestamps:** `created_at`/`updated_at` are managed by Eloquent; the Go code must set them.
- **Password hashes:** Laravel uses bcrypt with the `$2y$` prefix. Go's `x/crypto/bcrypt` expects `$2a$`/`$2b$`; normalize the prefix when verifying. Keep the same cost so existing users can log in without a reset.
- **Auth tokens:** if the frontend uses Sanctum/Passport/session cookies, the Go service must either validate the same tokens (read the `personal_access_tokens` table; tokens are stored as SHA-256 hashes) or an explicit cutover plan must exist. Ask before inventing a new auth scheme.
- **Queues/scheduler:** replace with a Go worker (e.g. `asynq` or `river`) and a cron runner. Do not drop scheduled behavior silently.
- **Eloquent relationships / eager loading:** avoid N+1; write explicit joins or batched queries.
- **Validation messages:** frontend may display them verbatim; keep wording and shape.
- **Files/storage:** match existing paths and URL structure for uploaded files.

Run Laravel and Go side by side behind a reverse proxy or gateway and route per-path to cut over gradually. Shared DB is fine during migration; the Go service must not break Laravel's invariants until Laravel is removed.

## Security

- Parameterized queries only (sqlc guarantees this).
- Hash passwords with bcrypt/argon2id. Compare secrets in constant time.
- Authn/authz in middleware; authorization checks in the service layer for resource ownership (replace Laravel Policies explicitly, don't forget them).
- CORS: explicit allowed origins (the Next.js app), not `*` with credentials.
- Rate limit auth and write-heavy endpoints.
- Limit request body size. Validate and sanitize all input. Validate uploaded file types and sizes.
- Secrets come from env/secret manager only. Never commit `.env`.
- Set sensible security headers. Cookies: `HttpOnly`, `Secure`, `SameSite` as appropriate.

## Next.js frontend rules

- Next.js App Router, TypeScript strict mode. No `any`; use `unknown` and narrow.
- Generate the typed API client from `/api/openapi.yaml` (e.g. `openapi-typescript` + `openapi-fetch`, or `orval`). Do not hand-write response types that drift from the spec.
- Centralize API access in one module (`/frontend/lib/api`). Components never call `fetch` directly against the backend.
- Base URL from env (`NEXT_PUBLIC_API_URL` for browser; a server-only variable for server components if different).
- Prefer Server Components for data fetching; use Client Components only for interactivity. Use TanStack Query for client-side server state.
- Validate forms with `zod` + `react-hook-form`; map backend field errors (`errors.field[]`) onto form fields.
- Handle loading, empty, and error states for every data view.
- When a Go endpoint replaces a Laravel one, the frontend should need zero changes. If it does need changes, call that out explicitly.

## Workflow expectations for the AI

- Before large changes, state a short plan. Prefer small, reviewable diffs.
- Don't invent endpoints, tables, columns, or env vars. If something is not in the repo or the spec, ask or look at the Laravel code.
- Don't refactor unrelated code or rename things "while you're there".
- Add or update tests with every behavior change; run `make test` and `make lint` and report results.
- Never run destructive commands (dropping tables, `migrate down`, deleting files, force-pushing) without explicit confirmation.
- Match existing patterns in the codebase over introducing new ones. If a better pattern exists, suggest it separately.
- When uncertain about Laravel behavior, say so and point to the file you'd verify rather than guessing.

## Common commands (keep Makefile in sync)

```
make run          # run API locally
make test         # unit + integration tests
make lint         # golangci-lint
make sqlc         # regenerate query code
make migrate-up   # apply migrations
make openapi-gen  # regenerate TS client for the frontend
```

## Definition of done

- Behavior matches the Laravel endpoint (verified by test or manual comparison)
- OpenAPI spec updated; TS client regenerated
- Tests added and passing; lint and `go vet` clean
- No secrets or PII in logs; errors mapped through the shared error handler
- Migration (if any) is additive and reversible