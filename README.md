# Xunji MCP

Self-hosted Go server for one Xunji (训记) account. ChatGPT connects over
Streamable HTTP with OAuth, Client ID Metadata Documents (CIMD) and an optional OpenID Connect provider.
This is an unofficial integration. Some Xunji APIs require a VIP subscription.

## Choose capabilities

Copy `.env.example` to a private `.env` file, restrict its permissions and fill
only the keys you need from the Xunji app. A missing or blank key removes its
tools from discovery and invocation. Keys stay on the server. Restart the
process and reconnect ChatGPT after changing them.

| Environment variable | Enabled tools (all prefixed with `xunji_`) |
| --- | --- |
| `XUNJI_TRAIN_KEY` | `get_training`, `list_plans`, `get_plan`, `preview_training` |
| `XUNJI_FOOD_KEY` | `get_meals`, `preview_meals`, `preview_custom_food`, `list_meal_templates`, `preview_apply_meal_template` |
| `XUNJI_FOOD_SEARCH_KEY` | `search_food`, using the separate search credential in the food Skill |
| `XUNJI_BODY_KEY` | `get_body`, `preview_body` |
| `XUNJI_TEMPLATE_KEY` | `get_templates`, `preview_templates` |

Training and personal templates share `list_movements`. If either capability is
enabled, startup fetches the official Chinese movement names once, validates and
saves them to `DATA_DIR/official-movement-names.txt`. Tool calls use the loaded
list without network access. Startup exits on a fetch, parsing, or disk error;
it never falls back to a list from an earlier run.
Any write-capable key enables `confirm`.
With all keys blank the authenticated endpoint exposes no tools.

## Choose access mode

**Without `MCP_BEARER_TOKEN` or OAuth configured, anyone who can reach
`/mcp` can use all enabled tools, including writes.** Keep anonymous mode on
a trusted network. Use `LISTEN_ADDR=127.0.0.1:8080` for local access. A
preview ID is the only secret needed to confirm a pending change in anonymous
mode. OAuth routes and the grant database are created only when OAuth is
configured.

Serve authenticated requests over HTTPS. If using OAuth, set all four
`OAUTH_*` variables. Partial OAuth configuration stops startup. Replace any
previous provider-specific names when upgrading. OAuth discovery failures
never enable anonymous access.

## Connect with a static bearer token

Set `MCP_BEARER_TOKEN` to a dedicated, randomly generated secret. Add
`https://xunji.example.com/mcp` as a Streamable HTTP MCP and configure your
client to send the secret in the `Authorization: Bearer <token>` header.
This credential grants access to every enabled Xunji tool, including previews
and confirmations. The `XUNJI_*_KEY` values authenticate upstream API calls.
Static bearer authentication can be used by itself or alongside ChatGPT OAuth.
To rotate the static token, update the secret on both ends and restart Xunji MCP.

## Connect ChatGPT with OAuth

1. Pick an HTTPS origin such as `https://xunji.example.com`. Register a
   confidential OIDC client with the exact redirect URI
   `https://xunji.example.com/.auth/oidc/callback`. Choose a provider such as Dex that
   provides a verified email.
2. Set `MCP_PUBLIC_ORIGIN` to the public origin without a path,
   `OAUTH_ISSUER` to the exact HTTPS OIDC issuer (including its path if applicable),
   `OAUTH_CLIENT_ID` and `OAUTH_CLIENT_SECRET` to the provider credentials and
   `OAUTH_ALLOWED_EMAIL` to the owner's exact verified address. All five are required for OAuth.
3. Build and run the service. By default it is a single instance: persist the writable
   data directory for UID 65532 because bbolt takes an exclusive file lock.
   For shared state and multiple replicas, see [PostgreSQL state](#postgresql-state).

   ```sh
   docker build -t xunji-mcp:local .
   docker run -d --name xunji-mcp --restart unless-stopped \
     --env-file .env -v xunji-data:/data -p 127.0.0.1:8080:8080 xunji-mcp:local
   ```

   Alternatively, export the variables and run `go run .` with Go 1.25+.
   `LISTEN_ADDR` defaults to `:8080`. `DATA_DIR` defaults to `data` locally
   and `/data` in the image. The binary does not load dotenv files.
4. Reverse proxy the entire origin over HTTPS, preserving paths, query strings,
   Authorization and Origin headers. Allow at least 90 seconds for upstream
   responses. Disable logging of credentials, request bodies and OAuth query
   parameters. No additional authentication proxy is required.

   ```sh
   curl -fsS https://xunji.example.com/healthz
   curl -fsS https://xunji.example.com/.well-known/oauth-protected-resource/mcp
   curl -fsS https://xunji.example.com/.well-known/oauth-authorization-server
   curl -i -X POST https://xunji.example.com/mcp
   ```

   Expect a 200 health check, the public resource URL ending in `/mcp`,
   `client_id_metadata_document_supported: true` and a 401 Bearer challenge.
5. Add `https://xunji.example.com/mcp` in ChatGPT. Choose OAuth and Client ID
   Metadata Document (CIMD), leaving scopes empty. Accept the consent page,
   log in through the provider and verify the enabled tools. For example, ask ChatGPT to
   list your current official training plans if training is enabled.

### Provider requirements

Use the exact issuer URL, including any tenant path and trailing slash.
At login the service reads the issuer's `.well-known/openid-configuration`
and caches discovery for one hour. The provider must support S256 PKCE,
`client_secret_basic` or `client_secret_post`, and the `openid email` scopes.
The service verifies ID token signature, issuer, audience, expiry and nonce.
A verified owner email must be available in the ID token or in UserInfo
with the same subject. Only HTTPS endpoints are accepted.

### Access and writes

In OAuth mode, only ChatGPT public clients and their matching redirect URIs are accepted.
The [Health Activity Relay](https://github.com/orangeboyChen/health-activity-relay)
OAuth flow uses S256 PKCE on both legs and rotates
refresh tokens. Access tokens last up to one hour. Sessions last up to 30 days.
Refresh token reuse revokes that session. Only credential digests are stored
in `oauth.db` (default) or the shared PostgreSQL grants table. In local mode,
stop the service and remove `oauth.db` to revoke all sessions. In PostgreSQL
mode, remove the account's relevant grant records while the service is stopped;
the database is private. Protect storage and environment as private data.

### PostgreSQL state

Set `XUNJI_DATABASE_URL` to a PostgreSQL DSN provided through a secret
to share OAuth grants (including login and authorization codes, access and
refresh token families), pending write previews, upstream rate limits and
custom movement identities across replicas. When templates are enabled, also
set `XUNJI_CUSTOM_MOVEMENTS_NAMESPACE` to the existing stable account namespace.
The database role needs permission to create the required tables and indexes
and read/write their rows. The state connection pool must allow at least two
connections per replica. All replicas must use the same account credentials,
OAuth settings, public origin, static bearer credential (if configured), and
database configuration.

`XUNJI_DATABASE_URL` takes precedence for both stores. If it is unset, the
deprecated `XUNJI_STATE_DATABASE_URL` and
`XUNJI_CUSTOM_MOVEMENTS_DATABASE_URL` still work independently as before;
upgrading alone does not move OAuth state to PostgreSQL. When both old
settings already target the same database, replace them with the new setting
using the same DSN and namespace; no data migration is needed. If the old
settings point to different databases, migrate the relevant tables before
switching to the common DSN.

The server automatically creates `xunji_oauth_grants` (when OAuth is enabled),
`xunji_pending_previews` and `xunji_upstream_quota`. OAuth token exchange is
serialized per account binding; a concurrent duplicate refresh revokes its
family, as in local mode. Preview confirmation is bound to the original
authenticated grant or static identity; a row lock prevents concurrent
submission and retries retain the original upstream request ID. The payload
contains private proposed training/meal/body/template changes and is removed on
success or after expiry (15 minutes; cleanup runs at startup and every minute).
Protect the database and its backups; never publish its contents. Upstream
quota reservations are shared and the process-local read cache is disabled in
shared mode to avoid stale cross-replica reads. Failure to initialize configured
PostgreSQL blocks startup; database failures never fall back to an anonymous
endpoint or the local store.

For migration from bbolt, first deploy the new version without changing
configuration if desired, then stop the old local-mode instance before setting
the shared DSN. Switching stores intentionally requires one new OAuth sign-in
and discards outstanding local previews; old grants are not imported or
silently resurrected. Keep the existing PVC until shared-mode sign-in,
refresh, preview/confirm and restart have been verified. After that,
`DATA_DIR` only needs a writable ephemeral directory (the official movement
catalog is refreshed on every startup). Replace the local PVC mount with an
`emptyDir` and scale only replicas with identical settings. For rollback,
stop shared-mode replicas before switching back; remove or securely retire
old local OAuth state to avoid restoring previously revoked sessions.

Use a preview tool first. Training edits require full data with the original
local ID, timestamps, notes and all movements and sets. Use a single cardio
movement without sets for native cardio. Body measurements use kg, percent
or cm and the upstream spelling `weist` for waist. Template edits use the
current versions and native movement format in the single Agent folder.

For new, simple weighted templates, send a stable `client_id` and `movements` with standard Chinese names and `sets[].reps`. For a new native template (timers, warm-up markers, bodyweight, per-side details, notes or rest times), send `movement` with each action’s exact Chinese `name` from `xunji_list_movements` and omit `key` and `label`. The MCP forwards the name and native fields unchanged; Xunji fills the action identity when the approved template is written. Native edits require `template_id`, current `base_version`, and synced `movement`; keep unchanged fields and rules intact.

### Choose official movement names

`xunji_list_movements` returns the complete official public **names-only** table in one call, with no arguments. On startup the server fetches the [Foveluy/Xunji-movements README](https://github.com/Foveluy/Xunji-movements), locates the table by its two column labels, checks consecutive numbering and uniqueness, and checks the declared total when present, and atomically writes the name column to `DATA_DIR/official-movement-names.txt`. Deployment therefore needs access to `raw.githubusercontent.com` and a writable data directory when training or templates are enabled. For each official movement in a training record or simple weighted template, select its exact Chinese name from this list and pass it unchanged as `name`. If there is no clear match, ask before writing instead of inventing a name. Neither of these writes needs a movement key. Xunji's training and official plan read APIs also omit native movement keys.

### Add custom actions to templates

Choose official Chinese names from `xunji_list_movements` first. When the user
explicitly wants an absent action, add an individual action to native `movement`
with `name`, `custom: true` and its settings; do not supply or guess a key.
Set `XUNJI_DATABASE_URL` and a stable, account-specific
`XUNJI_CUSTOM_MOVEMENTS_NAMESPACE` to enable this feature. The server
allocates or reuses a key after explicit confirmation and sends native
`key`/`label` to Xunji, preserving sets and rest. Template previews do not
allocate keys. Existing actions still need the original synced identity.
Recognized custom keys already saved in Agent templates are reused; conflicting
identities fail rather than being changed silently.

Use a dedicated PostgreSQL database and role with permission to create the
registry table. All replicas for this account use the same database and
namespace; the database uniqueness constraint makes concurrent assignments
reuse the same key. A different account must use a different namespace.
Provision and protect the database URL as a secret. The custom registry does not
create a global exercise entry upstream or change workout-log and superset support.

### Change progression on an existing native template

Sync the template first and use the original native movement key as the property
name in the template-level `rules` object. Edit only the intended entry and
send the current `template_id`, `base_version` and unchanged native `movement`
alongside the rules. For example, an existing movement with key `benchpress`:

```json
{
  "rules": {
    "benchpress": {
      "startReps": 6,
      "repsIncrement": 1,
      "targetReps": 10,
      "weightIncrement": 2.5,
      "resetReps": 6
    }
  }
}
```

This native rule uses camelCase, unlike the simplified `movements[].progression`
parameters. The rule key refers to the existing movement; it does not require
an MCP key lookup tool. If creating by name, sync the newly saved template for
the resolved key before adding the native rule in a separately approved edit.

Training, body, meal and custom food previews use upstream dry runs. Personal
template previews validate the payload and sync current versions before staging. Meal template
application is a local preview because the Skill specifies only the endpoint.
Its `application` object needs the upstream fields. Verify these against the
current Xunji API before using this operation.

Review the proposed changes in ChatGPT and explicitly approve before calling
`xunji_confirm` with the returned `preview_id` and `confirmed: true`. Keep
client-side write approvals enabled. The server checks the preview and, in OAuth mode, the grant, but cannot independently verify a human's chat message.
Previews expire after 15 minutes (also on restart in local mode). Retry an uncertain
result using the same preview ID to preserve the upstream request ID. Check the app
before initiating a new write. Reads may be cached for 60 seconds in local mode
only; PostgreSQL mode shares quota reservations rather than read caches. Requests
may wait up to 45 seconds for Xunji quotas. Dates use China Standard Time.

## Logs

Logs are written to stderr. The default `LOG_LEVEL=info` reports startup,
catalog initialization, successful previews and confirmations, and failures.
Use `LOG_LEVEL=debug` for successful read calls and upstream HTTP timings.
Logs record operation names, outcomes, durations and upstream HTTP status,
not credentials, owner/preview IDs, query strings, or training/request bodies.

## CI and release

Pull requests and pushes to main run formatting, module checks, vet, race
tests, a 90% overall statement coverage gate, release version tests and native
Linux AMD64 and ARM64 container smoke tests. Tests use synthetic data and
mock external services. No live Xunji keys or provider credentials are needed.

```sh
go vet ./...
go test -count=1 -race -covermode=atomic -coverpkg=./... -coverprofile=coverage.out ./...
./scripts/check-coverage.sh coverage.out
python3 -B -m unittest discover -s scripts
```

Run **Actions → Release → Run workflow** on main. Set an explicit version
such as `v0.1.0` or select a major, minor or patch bump. The workflow repeats
the checks, smoke-tests both native images, verifies the multi-platform
manifest at `ghcr.io/orangeboychen/xunji-mcp:<version-without-v>` and creates
a GitHub release with generated notes. Merging alone does not publish an image.


## MCP authentication sidecar

Route the public MCP endpoint and its OAuth discovery, authorization, token
and client registration endpoints to [mcp-auth-sidecar](https://github.com/orangeboyChen/mcp-auth-sidecar).
Direct the sidecar upstream to this application's private `/mcp` endpoint.
Keep any non-MCP routes on their existing handlers.

Set `MCP_SIDECAR_UPSTREAM_TOKEN` to a fresh secret of 32 or more bearer
characters and set the same value as `UPSTREAM_AUTH_TOKEN` on the sidecar.
Choose a different secret for each service, separate from its API key.
Set `MCP_SIDECAR_PRINCIPAL` to the exact escaped owner principal returned
by the sidecar, for example `local:owner` for an explicitly configured local
login. For OIDC the value is Go `url.PathEscape("oidc:" + issuer + "\n" + subject)`,
using the configured OIDC issuer and its verified subject. The configured
principal is the only OAuth identity that can use this service.

Remove the native MCP `OAUTH_*` settings from the business container.
Keep `MCP_BEARER_TOKEN` for existing direct API-key clients. If clients reach
the service through the sidecar, use `Mcp-Api-Key` for that same key instead
of an OAuth bearer token. OAuth metadata is served by the sidecar.

Keep the business DSN, movement namespace and Xunji service keys unchanged. The pending preview and quota tables stay in that database. Sidecar confirmations are bound to the OAuth grant, which survives token refresh. Start a new preview for a new grant. To retain the existing upstream cooldown namespace, set `XUNJI_QUOTA_SCOPE` to the current account's existing lowercase digest in `xunji_upstream_quota.scope`. Keep the same value on every replica and use a fresh scope for a different upstream account. Only quota lookups use this override.

Reauthorize the MCP connection after cutover. The old native table
`xunji_oauth_grants` stays in the previous database for rollback. To roll back,
restore the former OAuth routing and configuration with their prior database
before reconnecting clients. For the shared database and cleanup sequence,
see the sidecar deployment guide.
