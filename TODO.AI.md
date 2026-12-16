# Remaining work

- [ ] Implement and integrate the configured PostgreSQL, MySQL/MariaDB, and
  MSSQL drivers; `AI.md` PART 5 and PART 10 require those backends, but the
  current database package only compiles SQLite and libSQL. Unknown drivers
  now fail explicitly instead of attempting SQLite, but real driver support is
  still required before these backends can be considered complete.

- [ ] Verify and commit the PART 11 database anomaly controls. The implementation
  adds scheduled SQLite/libSQL integrity, foreign-key and schema checks, typed
  SQLite error-code classification, write rejection, and maintenance integration.

- [ ] Verify and commit the PART 13 request-statistics persistence. The lifetime
  total and rolling 24-hour buckets now use the database server-state store,
  restore at startup, flush every 60 seconds, and flush during shutdown.

- [ ] Create and link the Cairnbin project in ReadTheDocs, enable builds from
  this repository, and verify the published latest documentation URL. The
  configured org-project and project-only URLs return 404; this environment
  has no ReadTheDocs account connection or API token to import the repository
  and enable its hosted build.
