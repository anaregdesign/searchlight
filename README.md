# Searchlight

Searchlight is a multilingual full-text search service for server applications. It finds documents with an inverted index and ranks them with BM25. A search for `東京駅 Go` can require both the exact sequence `東京駅` and the word `go` in the same document.

**Specification stage.** [Issue #1](https://github.com/anaregdesign/searchlight/issues/1) tracks the initial contract. The [Lean model](formal/Searchlight.lean) covers posting membership, frequency changes and two storage operation bounds. This repository has no runnable service or published SDK yet.

```text
                          Application
                       /       |        \
             Flashlight    Searchlight    Whistle
             documents     full-text      messaging
                       \       |        /
                          Hitch SDK
                              |
                       Hitch Stores
                     Tarp in each Store
```

Each service uses Hitch independently. **Only Searchlight and Hitch are needed for search.** The application decides what to index and who may see it. It can use [Flint](https://github.com/anaregdesign/flint) for sign-in, [Flashlight](https://github.com/anaregdesign/flashlight) as a source and [Whistle](https://github.com/anaregdesign/whistle) to deliver work. Searchlight never opens their data. [Hitch](https://github.com/anaregdesign/hitch) owns distributed storage and [Tarp](https://github.com/anaregdesign/tarp) owns local persistence.

| Start here | What it defines |
| --- | --- |
| [Service contract](docs/specification.md) | Ownership, writes, multilingual matching, ranking and a worked example |
| [Storage design](docs/storage.md) | Ordered keys, physical cost, packed postings, atomic visibility and recovery |
| [Operations and delivery](docs/operations.md) | Service boundaries, deployment, CI and release policy |
| [Verification plan](docs/verification.md) | Acceptance cases, Lean obligations and evidence still needed |
| [Glossary](docs/glossary.md) | Shared terms and their defining requirements |
