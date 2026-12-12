# Vendored browser libraries

| Library | Version | License | Files | Loaded by |
|---------|---------|---------|-------|-----------|
| Swagger UI (`swagger-ui-dist`) | 5.36.0 | Apache-2.0; see `swagger-ui/LICENSE` and `swagger-ui/NOTICE` | `swagger-ui-bundle.js`, `swagger-ui-standalone-preset.js`, `swagger-ui.css` | `/server/docs/swagger` only |

Swagger UI was obtained from the official npm registry package archive:
`https://registry.npmjs.org/swagger-ui-dist/-/swagger-ui-dist-5.36.0.tgz`.
The archive integrity from npm metadata was verified as SHA-512
`Lt6/Kb0gXmLdiabLhvso4VdJP9V7qJWB0zh0gzeXUV3+CMOTzMmvpJRSXN7EAjfwixwmoi9ezDbLHiexC7lA9A==`.

GraphiQL is not vendored yet. The pinned `graphiql@1.4.7` release provides a
UMD bundle, but its documented browser usage also needs React, ReactDOM, and
GraphQL. The official `graphql@15.5.0` npm package archive has no browser UMD
bundle; assembling one requires a frontend bundling toolchain.
