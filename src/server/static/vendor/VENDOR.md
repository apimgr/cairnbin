# Vendored browser libraries

| Library | Version | License | Files | Loaded by |
|---------|---------|---------|-------|-----------|
| Swagger UI (`swagger-ui-dist`) | 5.36.0 | Apache-2.0; see `swagger-ui/LICENSE` and `swagger-ui/NOTICE` | `swagger-ui-bundle.js`, `swagger-ui-standalone-preset.js`, `swagger-ui.css` | `/server/docs/swagger` only |
| GraphiQL | 6.1.0 | MIT; browser dependency attribution is in `LICENSE.md` | `graphiql-vendor.js`, `graphiql.css`, `graphiql-graphql-worker.js`, `graphiql-json-worker.js`, `graphiql-editor-worker.js` | `/server/docs/graphql` only |
| React | 18.3.1 | MIT; included in the GraphiQL bundle | Included in `graphiql/graphiql-vendor.js` | `/server/docs/graphql` only |
| ReactDOM | 18.3.1 | MIT; included in the GraphiQL bundle | Included in `graphiql/graphiql-vendor.js` | `/server/docs/graphql` only |
| GraphQL.js | 16.11.0 | MIT; included in the GraphiQL bundle | Included in `graphiql/graphiql-vendor.js` | `/server/docs/graphql` only |
| Monaco GraphQL | 2.0.1 | MIT; package attribution is in `LICENSE.md` | `graphiql-graphql-worker.js` | `/server/docs/graphql` only |
| Monaco Editor | 0.57.0 | MIT; package attribution is in `LICENSE.md` | `graphiql-json-worker.js`, `graphiql-editor-worker.js` | `/server/docs/graphql` only |

Swagger UI was obtained from the official npm registry package archive:
`https://registry.npmjs.org/swagger-ui-dist/-/swagger-ui-dist-5.36.0.tgz`.
The archive integrity from npm metadata was verified as SHA-512
`Lt6/Kb0gXmLdiabLhvso4VdJP9V7qJWB0zh0gzeXUV3+CMOTzMmvpJRSXN7EAjfwixwmoi9ezDbLHiexC7lA9A==`.

GraphiQL package versions are pinned in `deps/docs-vendor/package.json` and
`deps/docs-vendor/package-lock.json`. Rebuild the browser bundle inside the
project's isolated Node container by running `npm ci` and `npm run build` from
`deps/docs-vendor`. The build writes the versioned bundles, the upstream
stylesheet, and the vendor bundle's extracted legal comments to
`static/vendor/graphiql/`. `LICENSE.md` contains the package attributions for
the worker bundles.
