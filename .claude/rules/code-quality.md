# Code Quality

## Anti-defaults (counter common Claude tendencies)

- No premature abstractions. Three similar lines beats a helper used once.
- Don't add features or improvements beyond what was asked.
- Don't refactor adjacent code while fixing a bug.
- No dead code or commented-out blocks. Git has history.
- WHY comments, never WHAT. If code needs a "what" comment, rename instead.

## Naming and Go conventions

- gofmt is mandatory (`make lint` fails otherwise). Go initialisms stay upper-case: `ID`, `URL`, `SHA256`, `BOLNumber`.
- Every file starts with a header comment saying what it holds; every function has a doc comment (docs/ARCHITECTURE.md §10).
- Booleans read as predicates (`isValid`, `hasS3`). Constructors: `New*`.

## Code Markers

`TODO(author): desc (#issue)` for planned work. `FIXME(author): desc (#issue)` for known bugs. `HACK(author): desc (#issue)` for ugly workarounds (explain the proper fix). `NOTE: desc` for non-obvious context. Owner and issue link required. Never `XXX`, `TEMP`, `REMOVEME`.

## File Organization

- Imports: stdlib, external, then `transitlog/backend/...`, blank line between groups (goimports order).
- Function order: public API first, then helpers in call order.
