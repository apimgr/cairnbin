# TODO

- [ ] Complete the full `make test` gate with `TOR_WAIT=30 I2P_WAIT=15`.
  Serialize runs only within this project; tests in independent repositories may
  run concurrently.
- [ ] Run `make build` after the test gate passes.
- [ ] Run browser E2E through a test-gate-supported invocation. The gate
  rejected both `bash tests/e2e.sh` and `./tests/e2e.sh` without running them;
  do not bypass the gate.
