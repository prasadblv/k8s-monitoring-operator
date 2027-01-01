# Operator Core Go Module

See [`../../docs/README.md`](../../docs/README.md) for the quickstart and
documentation index. Common commands run from this directory (or the repository
root Makefile, which delegates here):

```bash
make generate manifests   # regenerate deepcopy + CRD manifests
make test                 # unit tests with -race and coverage profile
make test-integration     # envtest integration tests (requires setup-envtest assets)
make test-e2e             # kind-based end-to-end scenarios
make verify               # lint + tests + architecture + contracts + coverage
```
