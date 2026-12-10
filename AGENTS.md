# AGENTS.md

Guidance for AI coding agents working in this repository.

This is an **Apso** service: a Gin + GORM backend generated from a declarative schema. The full
rules are at <https://docs.apso.ai/agents/rules>. The essentials are below. Read them before writing any
backend code.

## The contract

`.apsorc` at the project root is the source of truth for entities, fields, relationships, auth,
tenant scope, and indexes. To change the backend, change `.apsorc` and regenerate. Do not
hand-write what the generator produces.

## Hard rules

1. **Never edit anything under `autogen/`.** It is overwritten on every
   `apso generate`. Models, handlers, services, DTOs, and routes all live there.
2. **Put product code in `extensions/`.**
3. **Define each relationship exactly once** in the top-level `relationships` array. Apso
   generates the inverse side; defining both produces duplicate fields. Use
   `"bi_directional": true` if you need the inverse.
4. **Never invent `.apsorc` syntax.** Every valid key is documented at
   <https://docs.apso.ai/reference/apsorc>. If a key is not documented, it does not exist, so say
   so instead of guessing.
5. **Scope tenant-owned entities with `scopeBy`.** Generated enforcement for Go is not shipped yet (apsoai/cli#153). Until it is, check tenant access in extensions yourself and say so in the pull request. Say out loud which entities are intentionally global.
6. **State destructive migration and deployment risk before acting.** `apso deploy` pushes code
   and runs migrations against a real database.

## The loop

```bash
# edit .apsorc
apso schema validate
apso generate            # writes autogen/
go build ./...           # must compile
apso doctor
```

Database and runtime:

```bash
apso migrate             # write the migration and test it on a local copy of the database
make migrate-up          # apply pending migrations (goose, via cmd/migrate/main.go)
apso dev                 # local dev server (--docker for the compose stack)
apso deploy              # also runs migrations on deploy
```

## Layout

```
autogen/              GENERATED, never edit
  models/  handlers/  services/  dto/  routes/
extensions/
  middleware/
cmd/
migrations/
.apsorc               the schema contract
```

`rootFolder` is `.` and `autogenFolder` is `autogen` in this template, so generated code sits at
the repository root rather than under a `src` directory.

## Overriding a generated route

Gin panics on a duplicate method and path, so a hand-written handler on a generated path crashes
the service at startup. Set `"http": false` on the entity in `.apsorc` to suppress the generated
handler and routes while keeping the model, service, and DTOs. Removal is the only way to override
a generated route in Gin.

## Traps

- `enum` fields require a `values` array.
- Entity names that derive to SQL reserved words (`Order`, then `order`) need an explicit
  `"table"` value on the entity.
- Index every `ManyToOne` you intend to filter by: `"index": true` on the relationship.
- Entity names are PascalCase and singular in `.apsorc`; generated Go filenames are snake_case.
  Do not rename the generated files.

## MCP

If the Apso MCP server is connected (`apso mcp serve`), prefer its tools (`design_schema`,
`validate_schema`, `scaffold_api`, `setup_auth`, `start_dev_server`, `deploy_api`, `diagnose`, `report_issue`)
and read `apso://current-schema` before proposing changes.

## Before you finish

Validate passes, `go build ./...` compiles, `apso doctor` is clean, one real product workflow was
exercised end to end, every tenant-owned entity is scoped, and nothing under `autogen/` was
modified.
