# Mutation tables

A mutation table lists deliberate defects that a regression test must reject.
`tools/mutate.py` copies the repository for each entry, applies the defect to
the copy and runs the named test, which has to fail. The real tree is never
changed. The format is described at the top of `tools/mutate.py` and in
`tools/mutation-schema.json`.

## The anchor preflight

A full mutation run builds and tests a copy per entry, so it takes minutes and
usually runs in its own CI step. When code moves, an entry's `before` text can
stop matching, or its test can be renamed, and nobody notices until that slow
step fails. Overlook's mutation step failed on master for a while that way, and
Folkweave carried three entries whose anchors no longer matched.

`--check` catches that drift in about a second, without building or running
anything. For every entry it confirms that:

- the table is well formed, every name is unique and the file exists;
- `before` occurs exactly once in the file and differs from `after`;
- `run` names exactly one test, written `^TestName$`, optionally followed by
  `/subtest` (a `Fuzz` or `Example` name works too);
- that function is defined in a `_test.go` file in the entry's package, and
  the package directory is inside the repository.

It prints one line per problem, naming the table, the entry index and the
entry name, then exits with status 1. A clean run prints
`all N mutation entries match the tree` and exits 0.

```sh
python3 tools/mutate.py --check mutations/*.json
```

Why exactly one test: a pattern such as `TestDiscussionRoundTrip` without
anchors also selects every test whose name contains it, and an alternation
such as `^(TestA|TestB)$` hides which test actually catches the defect. When
one of the two tests is deleted the entry keeps passing on the other, and the
table no longer says what it proves. Pick the test that fails for the reason
the entry names.

## Adding it to an app's `make check`

Apps run the engine from their pinned comfylib through `scripts/comfy.py`.
Add a target next to `test-mutations` that lists the same tables, and make
`check` depend on it:

```make
MUTATION_TABLES := mutations/core.json mutations/previews.json

test-mutation-anchors: ## Check every mutation entry still fits the tree, without running tests
	python3 scripts/comfy.py mutate --check $(MUTATION_TABLES)

test-mutations: ## Check that regression tests reject every mutation
	python3 scripts/comfy.py mutate $(MUTATION_TABLES)

check: test-mutation-anchors ...
```

Use the same variable in both targets so a new table cannot be checked by one
and forgotten by the other. comfylib's own `make check` runs
`make test-mutation-anchors` first.

## Sharding in CI

`--shard I/N` runs only the entries whose position across all the tables,
counted from 0, leaves remainder I when divided by N. Shards `0/N` to
`N-1/N` together test every entry exactly once, so a CI matrix can spread a
long table over parallel jobs without dropping any:

```yaml
strategy:
  matrix:
    shard: [0, 1, 2]
steps:
  - run: python3 scripts/comfy.py mutate --shard "${{ matrix.shard }}/3" mutations/*.json
```

`--check` ignores `--shard` and always checks every entry. `tools/fuzz.sh`
takes the same `I/N` after its fuzz time and runs each of its targets for the
full time.

## Adoption

Every app with mutation tables should add the target: Folkweave, Imvault,
Songstead, Tidings, Witmoot and Overlook. Nothing needs deleting. Ad hoc
anchor checks in app tests (comfylib had one in `repo_test.go`, which stays
because it also validates the schema) can go once the target is in `check`.

When this was added (December 2026), the preflight found no stale anchors in
any app, but it found `run` patterns that select more than one test. Each
needs a one-line fix before the app can adopt the target:

- Folkweave: one unanchored `run` in `mutations/previews.json`.
- Overlook: one alternation in `scripts/mutations.json`.
- Songstead: four alternations and two unanchored patterns (checked in the
  `songstead-big-release` worktree).
- Tidings: one alternation in `scripts/mutations.json`.
- Witmoot: seven alternations across `community.json`, `integration.json`
  and `sandbox.json`.
- comfylib: thirteen such entries, now fixed. Each fixed entry was confirmed
  to be caught by the single test it now names.

Imvault's tables already pass.
