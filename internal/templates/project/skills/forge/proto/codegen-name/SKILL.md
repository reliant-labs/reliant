---
name: proto-codegen-name
description: Let two services that share a short name in different proto packages coexist with (forge.v1.service).codegen_name — the one name every per-service generated name (handler package, accessor, runtime name, hooks file, dashboard, MCP tools) derives from, while the wire contract keeps the proto name.
---

# Two services with one short name — `codegen_name`

forge names everything it generates for a service from its short proto name,
not its proto package: `internal/handlers/<pkg>/`, the mock, the composition
accessor (`g.Run()`), the runtime component name, the frontend hooks file and
query keys, the dashboard and the MCP tools. So `services.run.v1.RunService` and
`services.engine.v1.RunService` would both claim `internal/handlers/run/`, and
`forge generate` refuses the pair, naming both protos. Give all but one a
distinct generated name:

```proto
package services.engine.v1;

service RunService {
  option (forge.v1.service) = { codegen_name: "EngineRun" };
  ...
}
```

Every generated name of that service now derives from `EngineRun` (with or
without the `Service` suffix): `internal/handlers/engine_run/`, `g.EngineRun()`,
`engine-run-service-hooks_gen.ts`, MCP tools `engine_run_<rpc>`. The wire
contract keeps the proto name: procedures, Connect and protobuf-es identifiers
are unchanged, so clients see no difference. It must be a PascalCase
identifier. A service without it generates exactly what it did before.

What follows the name, and what does not:

| follows `codegen_name` | keeps the proto name |
|---|---|
| `internal/handlers/<pkg>/` and its package | the proto service and its procedures |
| its mock in `internal/handlers/mocks/` (`<Name>ServiceMock`) | the `*connect` handler and client identifiers |
| the composition field and accessor (`g.<Name>()`), `serviceRow<Name>` | protobuf-es and Go message types |
| the runtime component name (kebab case) | the open-procedure set and route paths |
| the frontend hooks file, its query keys and barrel namespace | |
| the observability dashboard, the MCP tools and their file | |

Renaming a service that already generated: set `codegen_name` to the new name,
move `internal/handlers/<old>/` to `internal/handlers/<new>/` (its package
clause too), update the `serviceRow<Old>` line in the service registry, and
run `forge generate`.
