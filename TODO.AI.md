# Remaining work

- [ ] Verify the PostgreSQL, MySQL/MariaDB, MSSQL, and remote libSQL backends
  against live database services. Driver code, dialect adaptation, shared
  configuration parsing, snapshots, and local tests are implemented; no live
  database service matrix is available in this environment.

- [ ] Connect this project to ReadTheDocs, enable builds from this repository,
  and verify the published documentation URL. The configured project URLs
  return 404, and this environment has no ReadTheDocs account connection or
  API token to import the repository and enable hosted builds.
