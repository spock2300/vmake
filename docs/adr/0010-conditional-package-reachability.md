# ADR-0010: Explain package reachability from the declarations used to build

- **Status:** Accepted
- **Supersedes:** imperative `OnRequire` scripts and the discovery-time option accessor contract

## Context

A package may have valid settings yet not participate in a build. Its own options configure it; another package may control whether it is reachable. For example, two clients can independently require the same transport. A forward trace of a callback run cannot tell an operator which unexecuted branch would have enabled the transport or which other client would keep it active.

## Decision

1. The adopter declares package edges with `AddRequires`, `AddRequiresIf` and `AddRequiresBy`. Discovery visits all branches without reading configuration. Static collection validates every term, including unselected branches. The resolver evaluates those declarations in order using the source package's filtering-time values. There is no second script path. This is an intentional breaking migration, not a new spelling for a callback.
2. Only reachability from the selected unit's roots establishes activity. Do not persist an enabled bit, turn a package edge into a target edge, or infer causality from the final value of a chip or toolchain default. A visible dependency index groups alternative declarations by canonical edge. Explanations distinguish source activity, predicate truth and the resulting path. Container boundaries apply to conditions, suggestions, changes and errors.
3. The configuration module searches backwards only on request. It can combine edits and revisit a changed path, but it does not invert arbitrary Go code or invent values for unconstrained options. Deactivation must break all remaining paths. Trials use the same evaluation and preview as editing. A successful smaller trial eliminates its supersets even if the remaining budget cannot certify that smaller group for publication. Limits protect latency; neither an empty result nor `complete=true` proves that no other solution exists.
4. A suggestion is bound to one unit and draft revision. Strict checks validate the whole proposed draft, including other units, under the declaration constraints of [ADR-0009](0009-pure-declarative-onbuild.md). A missing source is not a pass. Confirmation rechecks the edits, impact and any prior successful strict check. Only a confirmed group changes the in-memory draft; saving is separate. Undo must not overwrite subsequent edits. A cancelled operation discards its result, not necessarily the already running script.
5. The editor and `config explain` consume these same facts. The command cannot apply suggestions. Normal builds, rendering and navigation do not run the search. Existing `deps why` output and historical edge labels do not imply that `OnRequire` still executes.

## Alternatives and consequences

- Keeping the callback plus manually maintained hints would make inactive branches unverifiable. Running callbacks across a Cartesian product of option values would be expensive, incomplete and unsafe for ordinary navigation.
- An enable switch could contradict roots and several independent consumers. The operator chooses between visible, verified edit groups instead. A package can be preconfigured without enabling it.
- Adopters must migrate the tool and all interpreted scripts together, including native Go tests that import the script API. Read-only analysis is not a sandbox for arbitrary Go; initial workspace resolution still follows normal trust and repository rules.
