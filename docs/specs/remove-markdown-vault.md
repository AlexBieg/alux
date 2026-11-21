# Spec: remove the markdown vault system

## Summary

alux once read a markdown vault (a folder of notes set by `"vault"` in `settings.json`), indexed it in SQLite and moved it into the record store (`internal/records`) one note at a time through a migration ledger. That migration has finished, with nothing pending or in progress. This spec covers removing everything that reads the vault or drives the migration, so that agents read and write only the record store.

Out of scope:
- Renaming `vault_record`, `vault_record_read` or `KindVault`. "Vault" stays as the record store's name (decision 3), so the inventory never lists them for removal.
- Changing taint semantics beyond losing the vault's own setters.
- Editing the user's markdown notes or any record. The only data alux removes is its own four vault-side files (decision 2).

## Goals

- No code path reads `settings.json` `"vault"`, opens a vault file, or offers `vault_search`, `vault_read` or `vault_migration`.
- `internal/vault` is deleted, and nothing imports it.
- System and subagent prompts describe only the record store.
- Every skill still loads and dispatches.
- Each change in the sequence builds and passes `go test ./...` on its own.

## Inventory

Line numbers are taken from the tree this spec was written against. Re-run the sweep in [Verification](#verification) on the head you change, because a running build's tool descriptions can be ahead of this tree.

Verdicts:
- **Go**: delete.
- **Rewrite**: keep the surrounding code but drop or replace the vault part.
- **Keep**: shared with the record store, or a false positive.

### 1. The `internal/vault` package (about 4,300 non-test lines)

| File | What it is | Used outside the package by | Verdict |
|---|---|---|---|
| `vault.go` | `Root` (:40) and `TicketsDir` (:46) read `settings.json` (:56-71). Also `Resolve` (:77), `FolderCensus` (:156), `TicketTitle` (:235), `SystemNote` (:295, plus `readOnlyNote` :309), `Search` (:320), `Read` (:444) and `OffsetArg` (:582) | See the importer table below | Go |
| `index.go` | SQLite FTS section index at `paths.Cache/vault-index.db` (:154), including `Sensitive` (:693, :746) | Nothing outside the package | Go |
| `aliases.go` | LLM-generated search aliases at `paths.Share/vault-aliases.db` (:62) | Nothing outside the package. Its one table holds about 3,000 model-generated search phrases for note sections, keyed by a hash of each section's text and used for query expansion. They do not map onto entities. The record store keeps entity aliases in its own `entity_aliases` table (`internal/records/store.go:825`) and covers paraphrases through embeddings | Go, data discarded (decision 1) |
| `links.go` | Backlinks, validity, supersession and unresolved-link analysis | Nothing outside the package | Go |
| `lock.go` | Machine-wide write lock at `paths.Cache/vault-write.lock` (:27) | Nothing outside the package | Go |
| `status.go` | `Status`, `Rebuild` and `VaultReport` (:192) | The `/vault` command, through `session.go:1582` | Go |
| `store.go` | Note writers (`Create`, `Append`, `Replace`, `Edit`) | Nothing outside the package | Go |
| `trailers.go` | One-off trailer removal that archives to `paths.Share/removed-trailers.jsonl` (:213) | Nothing outside the package | Go |
| `*_test.go` (`vault`, `index`, `aliases`, `links`, `meta`, `status`, `taint`, `trailers`) | Package tests | n/a | Go |

Importers of `internal/vault`:

| Caller | Use | Verdict |
|---|---|---|
| `cmd/alux/main.go:47`, `:507-508`, `:549-554` | `Root` and `TicketsDir` passed to the resolver. Also `Setup.Vault`, and `commands.Unconfigured["vault"]` | Rewrite (drop) |
| `cmd/alux/serve.go:402` | `commands.Unconfigured["vault"] = !setup.Vault` | Rewrite (drop) |
| `internal/agent/vaulttools.go` | `vault_search` and `vault_read` | Go |
| `internal/agent/migrationtool.go:21` | `var vaultRoot = vault.Root` | Go |
| `internal/agent/automigrate.go:102` | `vault.Resolve` | Go |
| `internal/agent/system.go:14`, `:197`, `:232` | `vault.SystemNote()` in the system prompt | Rewrite (drop the part) |
| `internal/session/session.go:39`, `:1520-1523`, `:1575-1586` | Wiring for the `/vault` report | Rewrite (drop) |
| `internal/resolve/resolve.go:19`, `:95-97`, `:225` | Ticket-key titles from a vault tickets folder, tried before `Labels.TicketLabel` (:228) and the ticket server `r.ticket` (:231) | Rewrite. Drop the `vault.TicketTitle` branch (:225-227) along with `Resolver.Vault` and `Resolver.TicketsDir` (:95-97). Update `resolve_test.go:136-147` (decision 9) |
| `internal/subagent/{migrator,curator,research,verifier,reviewer,walkthrough}.go` | `"Vault: " + vault.Root()` in their prompts | Rewrite (drop) |
| `internal/{agent,subagent,session}/main_test.go` / `session_test.go:25-28` | Comments about isolating `HOME` so that `vault.Root()` is empty | Rewrite the comments. Keep the `HOME` redirect, because other settings need it |

### 2. Agent tools

| Piece | Location | Depends on it | Verdict |
|---|---|---|---|
| `vault_search` and `vault_read` | `internal/agent/vaulttools.go:17-97` | Main agent: `builtin.go:28`, `:108-110`. Subagents: research `research.go:132,139`; verifier `verifier.go:71,78`; reviewer `reviewer.go:25,36`; walkthrough `walkthrough.go:70,75`; curator `curator.go:90,98`; migrator `migrator.go:99,108`. Tests: `breakdown_test.go:50,66` (a "vault tools" row) | Go |
| `vault_migration` | `internal/agent/migrationtool.go` (description :23-28, schema :30-51, handlers :53-63, ops :93+, `vaultNotes` :160) and `migrationtool_test.go` | `builtin.go:31`, `:117`; `migrator.go:102,111`; `compact/ledger.go:104` | Go |
| Auto-migrate on read | `internal/agent/automigrate.go` (`AutoMigrateOn` :19, `AutoMigrate` :38, `claimAndStart` :83, `ledgerPath` :97, `recordsNote` :113) and `automigrate_test.go` | `cmd/alux/main.go:364-366`; settings key `auto_migrate` | Go |
| Compaction categories | `internal/compact/ledger.go:100-104` | n/a | Rewrite. Drop `vault_search`, `vault_read` and `vault_migration`; keep both record tools |
| Tool breakdown grouping | `internal/agent/breakdown.go:389` (the `vault` prefix) | The `/context` breakdown | Keep. The prefix still groups `vault_record*`. Update `breakdown_test.go` |
| `KindVault` tool kind | `internal/agent/agent.go:101-103`. Also used by `recordread.go:140-155`, `recordtools.go:246-251`, `ui/theme.go:18,101-103`, `ui/alux.go:146`, `session.go:1893`, and tests in `subagent/{stop,subagent,transcript}_test.go` | Record tools and the UI colour | Keep, under its current name (decision 3) |

### 3. Migration ledger

| Piece | Location | Depends on it | Verdict |
|---|---|---|---|
| `vault_migration` table | `internal/records/migrations/002_vault_migration.sql`, embedded as step 2 at `internal/records/store.go:28-29` and `:64`. Its own comment says to drop it once nothing is pending | Every existing store is at a `user_version` ≥ 2. `migrate()` (`store.go:124-155`) applies steps by index | Keep the step file, because deleting it would renumber every later step. Keep the table and its rows (decision 7). The cleanup in decision 2 does not touch it |
| Ledger Go API | `internal/records/migration.go` (`SeedMigration`, `Claim`, `Finish`, `MigrationStatus`, `NoteRecords`, `loadLedgerRow`, `ClaimTTL`, `ErrNothingToClaim`) and `migration_test.go` | Only `agent/migrationtool.go` and `agent/automigrate.go` | Go. `stamp`, `now` and `or` are defined here, so check for callers elsewhere in `records` before deleting and move any that are used |
| Record reads and writes | `recordread.go` and `recordtools.go` | Do not touch the ledger. Unfiled entries, episodes, pairs and the curator backlog (`curator.go:53-68`) are record-only | Keep |

### 4. Migrator subagent and its procedure

| Piece | Location | Depends on it | Verdict |
|---|---|---|---|
| Migrator definition, prompt and `StartMigration` | `internal/subagent/migrator.go` (definition :24-45, prompt :47-77, start :80, tools and handlers :98-112) and `subagent/automigrate_test.go` | Registered at `cmd/alux/main.go:303`. Listed in `subagent/screen_test.go:24`. The curator borrows `migratorModelName` (`curator.go:43,99`) | Go. Move the model name into `curator.go` first |
| Stored "migrate one note" procedure | Not in the repo. It is a procedure record in each user's store, found by searching for the phrase named in `migrationtool.go:23` and `migrator.go:53` | Only the migrator | A manual step after the removal ships: the user drops it with `vault_record` op `event`, event `dropped`. No code knows about this record (decision 5) |
| Harness descriptions of the migrator | Upkeep-agent list in the `task` tool description and roster text (`roster.go:318`, "vault filer") | n/a | Rewrite |

### 5. Prompts and standing text

| Text | Location | Verdict |
|---|---|---|
| Vault paragraph, folder census, read-only rule | `vault.SystemNote` / `readOnlyNote` (`vault.go:295-309`), pulled in at `system.go:232` | Go, along with the package |
| "The markdown vault is read-only, but this store is not" | `internal/agent/recordread.go:74`, `:80` | Rewrite to "Store durable knowledge with `vault_record` as you go…" |
| "not in this repo and not in the vault" | `internal/agent/webtools.go:49` | Rewrite to "not in this repo and not in the record store" |
| Egress clause "a vault note with any `sensitivity` marking" | `internal/agent/webtools.go:59`. Check whether `webtools_test.go:610` pins the wording | Rewrite (drop the clause) |
| Subagent prompts | migrator (all of it); curator :38, :74, :78; research :21, :63-71; verifier :55-57; reviewer :68-70; walkthrough :97-99; digest :14 (comment only) | Rewrite or Go |
| Stale comments | `subagent/subagent.go:130,136,156,347,820`; `taint/taint.go:2-10`; `ui/render.go:773`; `ui/ui.go:44`; `mockapi/mockapi.go:172` | Rewrite |
| Session prompt text | `session/session.go:1288`: "what jj, the record store or the vault already hold" | Rewrite |

### 6. Sensitivity and web-egress taint

`internal/taint` is a process-wide one-way latch (`Set`, `Tainted`) that does not import the vault. Two paths set it:

- **Vault setters (Go):**
  - `vault.go:330`: a search hit marked sensitive.
  - `:427`, `:432`: the regex fallback taints on any `sensitivity` frontmatter, and on a read error.
  - `:464`: a sensitive section.
  - `:481`: a whole note with any frontmatter `sensitivity`.
  - `:526`: supersession evidence.
  - `vault/taint_test.go`.
- **Record setters (Keep):**
  - `records/query.go:431-432`: a phi entity.
  - `:542-543`: a phi unfiled entry.
  - `:566-567`: a phi row.
  - `:531,539,554,563,572`: a read that fails partway.
  - `records/episodes.go:86`.
  - `records/candidates.go:167,322`.

Readers of the latch stay as they are: `webtools.go:258,302`, `browser.go:382,866`, `agent.go:837,854`, `session.go:765`, `prs/review.go:341` and `skillrun.go:172`.

**Behaviour change.** A vault note tainted on *any* sensitivity marking. A record taints only when it is `phi`. Once the vault is gone, taint depends entirely on the sensitivity that each migrated record was given. That was settled when the record was written, so nothing needs a replacement, but the release notes should say it.

### 7. Skills

A skill whose `requires.tools` names a tool the agent no longer has is refused at dispatch (`internal/subagent/subagent.go:581-589`). The checker also rejects evidence on a tool missing from `requires` (`skills/check.go:100-106`).

| File | Vault use | Effect when the tool is gone | Verdict |
|---|---|---|---|
| `skills/builtin/deep-research.yaml:5,9,33-37,81-82` | Requires `vault_search`; node `vault` has evidence on it; `not_for` mentions a "sensitive vault read" | Hard break | Rewrite. Rename the node to `records`, use evidence `vault_record_read` with `op == "search"`, and fix the order lists and `not_for` |
| `dev-intake.yaml:8,28,37,52,54,78` | Requires `vault_search` and lists it as evidence next to `vault_record_read` | Hard break | Rewrite. Drop `vault_search` and fix the prose |
| `spec-draft.yaml:8,21,25` | Same shape as `dev-intake` | Hard break | Rewrite |
| `spec.yaml:9,56` | Lists `vault_search` in `tools`; prose says "vault notes" | Refused at dispatch | Rewrite |
| `dev-cycle.yaml:9` | Lists `vault_search` in `tools`, with no evidence | Refused at dispatch | Rewrite (drop the entry) |
| `pr-review.yaml:10`, `pr-review-read.yaml:9,56-63,78` | Optional `vault_search`; node `vault` runs only when it is available | Silently skipped | Rewrite to the `vault_record_read` search |
| `dev-plan.yaml:26`, `spec-critic.yaml:29` | Prose only | None | Rewrite |
| `record-cleanup.yaml:5` | `not_for: migrating vault notes` | None | Rewrite (drop) |
| `skills/testdata/deep-research.yaml`, `skills_test.go`, `evidence_test.go`, `brief_test.go` | Arbitrary fixture tool names (`vault_search`, `vault_note`) | None | Rewrite. Swap in a neutral placeholder such as `notes_search` / `notes_read`, and rename the `vault` node, so the sweep comes back clean (decision 8) |

### 8. Commands, UI, settings and environment

| Piece | Location | Verdict |
|---|---|---|
| `/vault` command (`rebuild`, `aliases`) | `commands/commands.go:42-46` (`Context.Vault`), `:211-230`; `commands_test.go:55-147`, `:180`, `:210-224` | Go. Point the unconfigured-command test at another command such as `/prs` |
| Setup checklist row | `ui/welcome.go:22` (`Setup.Vault`), `:279`; `welcome_test.go:131`; `ui_test.go:294-303` (`/vault` completion), `:1198` | Go. Point the completion test at another command that has subcommands |
| `settings.json` `"vault"` | `vault.go:56-64`, `settings.example.json:4`, `README.md:117` | Go |
| `settings.json` `"tickets_dir"` | `vault.go:62,71`, `main.go:508`, `README.md:127` | Go |
| `settings.json` `"auto_migrate"` | `automigrate.go:19-32`, `README.md:126` | Go |
| `ALUX_VAULT_MODEL` / `llm.VaultModel` | `llm/llm.go:162-170` (no callers), `FEATURES.md:59`; also used as sample text in `recordtools_test.go:177,180` | Go. Change the sample text |
| `ALUX_ALIAS_MODEL` / `llm.AliasModel` | `llm/llm.go:174-180` | Keep. `session/topic.go:37`, `recap.go:36` and `explain.go:19` use it. Reword its comment so it no longer mentions vault aliases |

Unknown keys left in `settings.json` are ignored (`prs/config_test.go:11` relies on this), so existing settings files keep working.

### 9. Docs

| File | Lines | Verdict |
|---|---|---|
| `FEATURES.md` | Table of contents :21-22; :59; :79 (vault census); :117, :119 (tool rows); :261 (taint); :376 (research); :383 (migrator); :563-589 (Vault and migration sections); :682 (setup); :838 (`/vault`) | Go or Rewrite |
| `README.md` | :117, :126, :127 | Go |
| `settings.example.json` | :4 | Go |
| `docs/workflow-miner.md:54`, `mine/miner_test.go:112,118` | `vault_search` used as sample data | Rewrite with the same neutral placeholder (decision 8) |
| `docs/rule-conditions.md:41,63` | Name `vault_record` | Keep |

### 10. Incidental mentions

These match the sweep without depending on the vault. Each gets a neutral stand-in, so the sweep has no exceptions (decision 8):

- `records/candidates_test.go:59`: a filler string.
- `prs/config_test.go:11`: tests that an unknown key is ignored. Any other unknown key, such as `"unknown"`, does the same job.
- `ui/skillstrip_test.go`: "vault" used as a node name.
- `skills/evidence_test.go:275`: a local variable.
- `agent/breakdown.go:90`: a comment citing "vault tools at 2.4%" as an example row.

## Dependencies

```mermaid
flowchart TD
  S[skills YAML] -->|requires| VT[vault_search/read]
  P[prompts] -->|mention| VT
  VT --> V[(internal/vault)]
  AM[automigrate] -->|wraps| VT
  AM --> L[(ledger API)]
  MT[vault_migration] --> L
  MT --> V
  MG[migrator] --> MT
  CMD[command, welcome, resolver] --> V
```

The dependencies set the removal order. First take away every reason anything needs the vault tools. Then remove the migration machinery, which sits on top of them. Then remove the tools and the other entry points. Remove the package last.

## Order of removal

Each change builds and passes `go test ./...` on its own. Each one also leaves every skill loadable: `go test ./internal/skills/...` loads the built-in set.

1. **Point skills and prompts at the record store.** No Go API changes in this step.
   - Rewrite the skill YAML from §7 so that none requires or depends on `vault_search`.
   - Change the shared prompt text in §5 that does not depend on the package: `recordread.go:80`, `webtools.go:49`, `session.go:1288`, and the subagent prose that does not call `vault.Root()`.
   - Keep the egress clause until change 3, because vault reads still taint until then.
   - Rename the stand-in fixtures and incidental mentions in §7, §9 and §10 to neutral placeholders.

   This step is safe because the vault tools still exist, so skills merely stop depending on them, and fixtures name no real tool.

2. **Remove the migration machinery.**
   - Delete `agent/automigrate.go`, `agent/migrationtool.go`, `subagent/migrator.go` and their tests.
   - Delete `records/migration.go` and `migration_test.go`.
   - Move `migratorModelName` into the curator.
   - Unwire `cmd/alux/main.go:303` and `:364-366`, `builtin.go:31` and `:117`, and `compact/ledger.go:104`.
   - Remove `auto_migrate` from the README and the migrator and `vault_migration` rows from `FEATURES.md`.
   - Leave step 002 embedded, so new stores still create the empty table, and existing tables keep their rows (decision 7).

3. **Remove the vault read tools and their prompt.**
   - Delete `agent/vaulttools.go` and unwire `builtin.go:28` and `:108-110`.
   - Remove the vault tools from each subagent's toolset and the `"Vault: "` prompt lines.
   - Drop `vault.SystemNote()` from `system.go`.
   - Drop the vault clause of the egress sentence (`webtools.go:59`).
   - Update `breakdown_test.go`, compaction categories and `FEATURES.md` (tools, census, taint).

4. **Remove the remaining entry points and the package.**
   - Delete the `/vault` command and its `Context.Vault`, the `Setup.Vault` row and `Unconfigured["vault"]` (`main.go`, `serve.go`).
   - Delete the resolver's `vault.TicketTitle` branch, `Resolver.Vault` and `Resolver.TicketsDir`, and their wiring at `main.go:507-508`. Also delete `llm.VaultModel`.
   - Delete the `vault` and `tickets_dir` settings and docs.
   - Delete `internal/vault/`.
   - Add the one-time startup cleanup from decision 2. It removes these files if they exist: `paths.Cache/vault-index.db` and `paths.Share/vault-aliases.db` (each with its `-wal` and `-shm` sidecars), `paths.Cache/vault-write.lock`, and `paths.Share/removed-trailers.jsonl`. It names those exact paths and never globs, so it cannot touch the user's notes or `records.db`.
   - Reword the comments in `taint.go`, `subagent.go`, `render.go`, `ui.go` and `mockapi.go`.
   - After this change, `go list -deps ./... | grep internal/vault` is empty.

No schema step is added: the `vault_migration` table stays (decision 7).

Changes 3 and 4 can merge into one change if reviewers prefer a single deletion. They are split because change 3 changes what agents see, while change 4 is mostly mechanical.

## On-disk state

| File | Location | After removal |
|---|---|---|
| `vault-index.db` (plus `-wal`/`-shm`) | `paths.Cache` | Deleted by the startup cleanup (decision 2). It was a rebuildable cache |
| `vault-aliases.db` (plus `-wal`/`-shm`) | `paths.Share` | Deleted by the startup cleanup. Its search phrases are discarded (decision 1) |
| `vault-write.lock` | `paths.Cache` | Deleted by the startup cleanup |
| `removed-trailers.jsonl` | `paths.Share` | Deleted by the startup cleanup. It holds text cut from the user's notes, and is deleted knowingly (decision 2) |
| `vault_migration` table in `records.db` | `paths.Share` | Kept as is, with no drop and no export. No code reads it after change 2. It is the only place that keeps each note's status and skip reason (decision 7) |
| The vault folder itself | User-chosen | Never touched. It is the user's data, and record sources still point into it (decision 4) |

The cleanup runs on every start, but it costs only a few failed `stat`s once the files are gone. It can be deleted a few releases later.

## Verification

Run these per change and once after the last one:

- `go build ./... && go vet ./... && go test ./...`
- After change 4: `go list -deps ./... | grep -c internal/vault` returns 0.
- Reference sweep (repo root). After change 4 it must return nothing:
  ```
  rg -n -i 'vault' --glob '!docs/specs/**' --glob '!<cleanup file>' \
    --glob '!internal/records/migrations/002_vault_migration.sql' \
    --glob '!<tool-list guard test>' --glob '!cmd/compactprobe/**' \
    | rg -v 'vault_record(_read)?|KindVault|002_vault_migration\.sql|\[\]string\{"vault", '
  ```
  The filters cover every allowed survivor: the kept names from decision 3, the `breakdown.go` prefix list that groups the kept tools (`internal/agent/breakdown.go:389`), and step 002 with its embed line in `records/store.go`, which stay embedded. The cleanup file and its test are excluded by path, because they have to name the files they delete, and so is the tool-list guard test below, because it has to name the tools it checks for. `cmd/compactprobe` is excluded too: it scores compaction against recorded transcripts, which hold vault calls, so it keeps classifying them. Anything else the sweep prints is a leftover.
- `rg -n 'vault_search|vault_read\b|vault_migration|auto_migrate|tickets_dir|ALUX_VAULT_MODEL|vault-index|vault-aliases'` returns nothing outside `docs/specs/`, the cleanup file and its test, the tool-list guard test, `cmd/compactprobe/`, `records/migrations/002_vault_migration.sql`, and its embed line in `records/store.go`.
- Add one test with a named defence: the main agent's tool list and each subagent definition's tool list contain no tool named `vault_search`, `vault_read` or `vault_migration`. Re-registering any of them through a leftover `builtin.go` or subagent toolset entry turns it red.
- Add one test for the cleanup. It runs under a temp `HOME` that holds all four files (both databases with their sidecars), a `records.db`, and a vault folder with one `.md` note. Afterwards the four files and the sidecars are gone, and `records.db` and the note are byte-identical. Widening the path list, or switching it to a glob, turns it red.
- After release: the user drops the stored migration procedure by hand (decision 5).
- Smoke check: start alux with an old `settings.json` that still sets `"vault"`. The welcome screen should show no vault row, `/vault` should be unknown, and `deep-research` should dispatch.

## Open questions

None. Every question raised while drafting is settled below.

## Decisions

1. **Alias data is discarded.** `vault-aliases.db` is not entity aliases. Its single table holds model-generated search phrases for note sections, keyed by a hash of each section's text and used only to expand queries. Those phrases cannot map onto entities, and record search already covers paraphrases through embeddings. The file and its code go with the rest of the vault.
2. **alux deletes its vault-side files once.** A startup cleanup removes `vault-index.db` and `vault-aliases.db` (with their sidecars), `vault-write.lock`, and `removed-trailers.jsonl`, if they exist. The last of these holds text cut from the user's notes, and is deleted knowingly. The cleanup never touches the vault's markdown notes or the `vault_migration` table.
3. **Names stay.** `vault_record`, `vault_record_read` and `KindVault` keep their names. "Vault" remains the record store's name.
4. **Vault-path sources stay as they are.** Migrated records keep `source: {type: file, ref: <Folder/Example.md>}` as provenance, and nothing in the store changes. Sources are immutable by design. The notes stay on disk, so the paths still resolve. Only alux's tools for opening them go away.
5. **The user drops the migration procedure.** After the removal ships, the user drops the stored procedure record with `vault_record` op `event`, event `dropped`. No code knows about that record.
6. **No read-only fallback.** `vault_read` goes with everything else, and there is no hidden or read-only version. The notes stay on disk and can be read as plain files.
7. **The ledger table stays.** `vault_migration` is neither dropped nor exported. It stays in `records.db`, unused once the ledger code is gone, because it holds each note's status and skip reason, which exist nowhere else.
8. **Stand-in names are renamed.** Fixtures, sample data and incidental strings that use `vault_search` or "vault" only as a stand-in get a neutral placeholder, so the reference sweep comes back clean with no exceptions.
9. **Ticket titles need no new lookup.** `Store.TicketLabel` (`internal/records/labels.go:31`) already resolves a key to a ticket entity by name or alias and returns its title, refusing phi entities. A key with no entity still falls through to the ticket server. In the live store, every ticket folder in the vault had a matching ticket entity, so dropping the vault branch loses no titles.
