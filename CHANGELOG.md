# Changelog

All notable released changes are documented here. Compatibility follows each
published major; main follows the v2 module.

## Unreleased

### Fixed

- Copy restriction-facet namespace maps and annotation content when adding a
  simple restriction, restoring the builder's owned-input snapshot. Caller or
  returned-document mutations no longer change later builds. Trusted finite
  construction, resolved component projections and pinned XSTS ingestion
  retain their existing limits; no XML Schema support boundary changes.

### Documentation

- Clarify mutable schema/builder inputs, copied compiled components, explicit
  resolver ownership, cooperative cancellation, numeric and pattern limits,
  trusted diagnostic projections, and non-canonical serialization without
  changing the v2 API or XML Schema support boundary.

## 2.2.0 - 2026-12-22

### Changed

- Run CI with this repository's own `scripts/check.sh` and standard tools
  pinned in `tools/go.mod`: `go vet`, race-enabled tests, glippy, govulncheck,
  gosec, gitleaks and apidiff, plus the XSTS conformance and JAXP
  interoperability checks and a fuzz smoke. The repository no longer depends
  on go-library-tools; `.golib.yaml`, `modules.json`, `packages.json`, the
  Makefiles, the cspell setup, the API export baselines, the mutation baseline
  document and the `.verification` evidence are removed.

### Fixed

- Unite the attribute wildcards of a complex type extension by namespace, as
  XSD 1.0 §3.10.6 cos-aw-union clauses 1 to 6 define, instead of joining their
  namespace tokens. Extending a base whose wildcard is `##other` with a
  wildcard that lists namespaces compiled to `##other` plus those tokens,
  which failed with "##other must be the only wildcard namespace"; it now
  gives `##other`, `##other` of no namespace or `##any`. A union that clause
  5.3 makes not expressible, `##other` with a set that holds `##local` but
  not the other wildcard's target namespace, is a schema error named after
  the complex type or element.

  Schemas and instances these rules now accept:
  - Extensions where one wildcard is `##other` and the other lists
    namespaces, which failed to compile before.
  - An undeclared attribute in the type's own namespace on a type whose base
    has `##other` in `urn:test` and that extends it with an attribute group
    whose `##other` is declared in another namespace, such as `urn:imp`.
    Clause 4 makes the union not(absent), where earlier releases kept
    not(`urn:test`) and rejected that attribute.

  Schemas these rules now reject:
  - A restriction of such a type with `anyAttribute namespace="##other"`.
    Its not(`urn:test`) is not a subset of the base's not(absent), so it
    fails with "attribute wildcard is not a valid restriction of its base".
  - An extension whose union clause 5.3 makes not expressible, described
    above.

## 2.1.0 - 2026-12-16

### Added

- Add `Wildcard.TargetNamespace`, the effective target namespace of the
  schema document that declared a wildcard. Compilation sets it and resolves
  `##targetNamespace` to that namespace, or to `##local` when it is empty.

### Fixed

- Intersect attribute wildcards by namespace constraint, as XSD 1.0 §3.10.6
  cos-aw-intersect defines, instead of comparing namespace tokens. `##other`
  intersected with a set now keeps the set minus that namespace and
  `##local`, and `##targetNamespace` matches its resolved namespace.
  Wildcard restriction follows cos-ns-subset, and validation and particle
  overlap checks read `##other` against the wildcard's declaring schema
  rather than the type that uses it. The intersection keeps the local
  wildcard's id and annotation, as §3.4.2 clause 2.2.1 requires; when the
  local wildcard alone is `##any`, the referenced group's are kept as
  before. When both are `##any`, the local one's are now kept, where
  2.0.4 kept the group's.

  Schemas these rules now reject, as XSD-DEC-004 requires naming:
  - Two `##other` attribute wildcards from different target namespaces on
    one type or attribute group; their intersection is not expressible
    (src-ct.4, src-attribute_group.2).
  - A `##other` attribute wildcard restricting an imported base's `##other`.
  - An extension in one namespace that appends its own element after an
    imported base ending in `xs:any namespace="##other"
    maxOccurs="unbounded"`. This common extensibility pattern now violates
    Unique Particle Attribution, because the base's `##other` excludes only
    the base's namespace and so also matches the appended element.

  Schemas and instances these rules now accept:
  - Restricting a `##any` or `##other` wildcard to a namespace set that
    the base allows.
  - Attributes and elements that an imported or no-namespace schema's
    `##other` allows in the referencing type's namespace.

## 2.0.4 - 2026-12-15

### Fixed

- Compile attribute wildcards whose literal namespace lists have no token in
  common to a wildcard that admits no namespace, as XSD 1.0 §3.10.6 defines,
  instead of panicking when a third attribute wildcard followed on a complex
  type or attribute group. `##other`, `##local` and `##targetNamespace` are
  still compared as literal tokens. Anonymous complex types no longer widen
  such an empty intersection to the next referenced group's wildcard. A
  restriction that derives this empty wildcard now needs a base attribute
  wildcard (XSD 1.0 §3.4.6 clause 4.1). An extension that derives it now
  unions it with the base wildcard and takes the weaker processContents, so a
  strict base with a skip extension admits undeclared base-namespace
  attributes that it used to reject (XSD 1.0 §3.4.2 clause 3.2.2.1.2).

## 2.0.3 - 2026-10-22

### Changed

- Publish the current source and documentation with a fresh immutable tag.
- Build with Go 1.27.3 to address GO-2026-6809 in `crypto/x509`.
  Consumers should use Go 1.27.3 or newer.

## 2.0.1 - 2026-10-10

- Select Go 1.27.2 for verification and compatible shared analysis tooling,
  retaining the public Go 1.27.0 minimum. Windows consumers should rebuild
  and redeploy with patched Go to address the standard-library GO-2026-6604
  advisory; upgrading XSD alone does not patch an existing binary's runtime.

## 2.0.0 - 2026-10-08

- Publish the separate `/v2` module with finite owned-work admission and
  categorical default reporting. Migrate imports and review finite limits;
  no corrected v1 release is included. The preparation entries below describe
  changes leading to this publication, not the current publication state.

### Security guidance

- Identify published v1.0.0 and v1.1.0 diagnostic-privacy, independent-work
  admission and owned-cancellation limitations. Document temporary caller
  controls and the planned incompatible v2 remedy without claiming a fixed
  v1 or published v2 release. Private report triage continues.

### Changed (next major)

- Admit each compiler root, reference and resolved URI before identity parsing,
  cache lookup or resolver dispatch. `compile.Limits.MaxURIBytes` and the
  independent `resolve.FileOptions.MaxURIBytes` default to an inclusive 64 KiB;
  negatives are invalid. Refusal preserves typed limit errors and publishes
  no Set or Resource, while observed cancellation retains priority. Existing
  schema-content byte limits remain independent.

- Retain only unqualified `appinfo` `id` and `source` metadata, admitting every
  retained byte. Foreign extension attributes remain accepted but ignored;
  they cannot replace standard metadata or bypass its model allowance.

- Confine every XSTS metadata, schema, instance and imported-schema read with
  one run-owned directory capability. Relative in-root symlinks remain usable;
  outside-root targets and absolute symlinks are rejected.
  Fixture-access refusals cannot satisfy an expected invalid-schema result.

- Stop resolver-chain fallback when cancellation becomes observable after a
  child returns. Cancellation retains its standard cause and publishes no
  resource; a fresh live invocation still uses ordinary not-found fallback.

- Observe compiler-owner cancellation after resource resolution, before
  returning catalog-cached documents or charging and parsing new resources.
  Canceled compilation still publishes no schema set and remains reusable
  for an independent live invocation.

- Prepare the root `github.com/faustbrian/go-xsd/v2` module identity for the
  security admission and safe-default reporting changes below. Insert `/v2`
  before package suffixes when adopting the future release. Existing v1
  dependencies and public consumer types remain on their selected v1 line;
  publication and release qualification are not implied by this preparation.

- Bound schema-parser namespace copies/declarations and retained string/copy
  work independently of serialized input. Add finite zero-default allowances
  through `ParseOptions` and per-document compiler limits; annotation capture
  and derived text are admitted at their allocation owners. Existing namespace,
  QName and annotation semantics remain unchanged within the allowances.
  This tightens acceptance for the next major; no release is implied.

- Admit Memory and Catalog constructor inputs against finite count and cumulative
  string/content-byte limits before owned allocations and URI processing.
  Memory also caps individual resource content. Add `MemoryOptions`,
  `CatalogOptions` and explicitly named `WithOptions` constructors; existing
  constructors retain their signatures but use finite defaults. This tightens
  acceptance for the next major; no release is implied.

- Redact public compiler and built-in resolver error output to fixed categories,
  preserving cause inspection and sentinel classification through unwrapping.
  Exact standard cancellation/deadline errors stay unchanged. Failed operations
  publish no partial schema set or resource, and resolver chains still fall back
  only on not-found errors. File-open failures retain their underlying OS cause.
  This intentionally changes default error output for the next major; use
  explicit trusted inspection for detail. No release is implied.

- Bound XML Schema pattern class-subtraction depth at 256 (outer class counts
  as one), independently of XML depth and byte limits. Add
  `datatype.CompilePatternContext` and propagate compiler/validator contexts
  through pattern translation; `CompilePattern` remains a synchronous bounded
  wrapper. Cancellation returns its original cause without a partial result.
  Standard-library compilation and matching cannot be interrupted in flight.
  The depth ceiling tightens acceptance for the next major; no release is implied.

- Redact `Diagnostic` and `Location` supported pointer/value formatting, JSON
  and logging to fixed categories. Exported fields and explicit detailed report
  projections remain available for trusted inspection. This intentionally
  breaks default structured encoding for the next major; no release is implied.
  Invalid Go format verb/type combinations can bypass formatting methods and
  expose raw fields; use supported verbs or format an explicitly redacted string.

- Bound validator-owned string payload with `validate.Limits.MaxBytes` in
  addition to serialized input, and bound cumulative namespace scope copies and
  declaration insertions with independent `MaxNamespaceEntries` (zero selects
  1,000,000). Tree clone admission checks known attribute and direct-child counts
  before allocating capacity. This tightens acceptance for the next major;
  callers may adjust these policies independently. No release is implied.

- Make `ParseError` default text, supported pointer/value formatting, JSON and logging
  expose only `xsd: parse failed`, without evaluating supplied cause callbacks.
  This intentionally breaks verbose error formatting for the next major;
  trusted callers retain `Location`, `Err`, `Unwrap`, `errors.Is` and
  `errors.As` for explicit inspection. No release is implied.

- Bound cumulative compiler-owned particle copies and synthesized extension
  wrappers, including temporary redefine content, with the independent
  `compile.Limits.MaxParticleCopies` policy. Zero selects 1,000,000 slots per
  compilation; callers may raise it independently for valid schemas requiring
  more copy work. This intentionally tightens acceptance for the next major
  release. `MaxParticles` still bounds only the final retained particle count;
  `MaxDepth` still bounds schema-document composition. No release is implied.

### Fixed

- Honor compilation cancellation after schema graph loading, including group
  expansion, component checks, and schema-set publication. Cancellation returns
  the context error without publishing a partial set and leaves reusable
  compilers available for subsequent calls.

- Honor instance-validation cancellation after reads and throughout schema
  assessment, particle matching, facets, and identity processing. Canceled
  validation returns the context error and no partial result; caller-provided
  readers remain responsible for interrupting their own blocked reads.

## 1.1.0 - 2026-10-01

### Changed

- Require Go 1.27.0 instead of Go 1.26.6. Upgrade consumer toolchains
  before adopting v1.1.0; XSD APIs, implemented schema support, validation
  behavior, and serialization contracts are unchanged.
- Point current verification guidance at the canonical CLI and owned
  package operations after the shared-runner migration.

- Keep reusable CI and its checked-out tooling on the same v1.8.4 source
  while retaining the checksum-verified v1.4.0 CLI bootstrap.

- Align the immutable API evidence path with the released v1 line without
  changing the recorded public API.

- Adopt the `go-library-tools` v1.3.0 schema-v2 cohesion contract and local
  `make cohesion` gate without changing XSD API or runtime behavior.
- Pin reusable CI to the v1.3.0 workflow and enforce cohesion metadata in the
  repository's required CI contract.

- Upgrade the checksum-pinned `go-library-tools` CLI and reusable CI workflow
  to immutable v1.4.0 W14 enforcement, add online specification governance to
  local `make ci`, and preserve the XSD API, runtime behavior, schema-v2
  cohesion contract, and package-owned gates.
- Enforce the same immutable v1.4.0 contract in required CI.

- Adopt checksum-pinned `go-library-tools` v1.2.0 and its immutable workflow
  so CI executes offline and online specification decision enforcement while
  retaining package-owned conformance, interoperability, fuzz, benchmark, and
  mutation evidence.

### Added

- Add machine-enforced [specification decisions](docs/specification-decisions.md),
  conformance bindings, append-only decision history, and separately monitored
  XSD, XSTS, XML, and Namespaces authorities. The JAXP lane remains a
  validity-only maintained-peer comparison, and XSTS results are explicitly
  bounded to the documented matrix rather than universal XSD conformance.

  Decision records: XSD-DEC-001 sha256:19b15b0bd7434c126bbdb9db9f3734542e21c511143a9257665b97024b05a84c;
  XSD-DEC-002 sha256:63c571267586feb8322b0f6906c4bcfdf75319ebbad4b41de319fb16a87dd19c;
  XSD-DEC-003 sha256:04525d003609b510a47435b78b4e8b6ed78396736721d4a93dbcb89f0efd4af0;
  XSD-DEC-004 sha256:8468098c06390f78827e924e7016f63ce99adf55a2445e54ae3d7cdac79d63b7;
  XSD-DEC-005 sha256:f32588e1e92c5d00a0283f98bde8dab4101a8f53c9fc2236d7bb4e657afb2d3f;
  XSD-DEC-006 sha256:00b0ad09f357d201fa52f7ae16a78025d12a413161edcb79dfc14713f02abb5d;
  XSD-DEC-007 sha256:4f64b7f6669be863ee08acad02f0d81eceb4eda575822afbca8230f00af2db90;
  XSD-DEC-008 sha256:a59307791251be1eccadac67afd10cbc2fc7327c55718272a8085970dec123a7;
  XSD-DEC-009 sha256:724e67326f218ab1609b03b042295f33aff31ceb41134151164958b6d52ed073;
  XSD-DEC-010 sha256:cd1a11dccde7706717bb424e7b673e466080e7985d5c13b7cf612f474995f499;
  XSD-DEC-011 sha256:c9fd12a12a0355471cf92bd550074b97440361401a33a11889f8cea2b56951c6;
  XSD-DEC-012 sha256:f4cdd5fd86022abcb75d0a29d424c1e68e0ba2a11fc463d5a7a023e953de13e6;
  XSD-DEC-013 sha256:7da45bc35a12cf7041458bd8a81b7f75b16a759823da9b09630e8bb42e198463.

### Documentation

- Clarify that all packages share the root module's `v<version>` tags and
  correct the immutable v1.0.0 publication date.

- Add canonical v1 installation, Go support, package selection, a
  compiler-checked example, and support and security navigation.

- Publish the module's family, capabilities, ownership, lifecycle, supported
  environments, package selection, and delivery status, and link the README to
  the immutable v1.3.0 ecosystem index and family guidance.
- Advance ecosystem and Protocols and descriptions family guidance to the
  immutable v1.4.0 documentation release.

- Remove the archived monorepo documentation link; package guidance remains in
  the repository-owned documentation.

## 1.0.0 - 2026-08-26

### Changed

- Exclude intentional nested modules from root local-proxy archives so local,
  bootstrap, CI, and public module checksums describe the same source
  boundary.

- Track the pinned documentation-tool lockfile so clean CI checkouts install
  the exact validated cspell dependency.

- Reconcile standalone dependency checksums against deterministic current
  module archives so CI, local verification, and release consumers resolve
  identical content.

- Harden standalone documentation validation with deterministic spelling and
  link checks, package-specific documentation gates, and repository-local
  contributor guidance.

### Documentation

- Link the package README to the repository-wide Golib documentation portal.

### Changed

- Publish the module from its standalone `github.com/faustbrian/go-xsd` identity while preserving its documented API and behavior.
- Validate native and JAXP benchmark output with the standard shell toolchain
  so clean Linux CI runners do not require an undeclared ripgrep installation.
- Link conformance and migration guidance directly to the canonical
  specification decision register.
- Delegate local mutation checks to the canonical exact-100 repository runner
  instead of a reduced package-local efficacy threshold.
- Avoid retaining a pre-compilation complex-type lookup that must be refreshed
  after recursive base compilation.
- Execute API compatibility tooling against the isolated module graph so owned
  dependency source changes cannot conflict with release checksums.
- Require exact per-production-package coverage with the pinned XSTS corpus,
  including serializer partial-write and reflection-budget failure paths.
- Clarify simple-content base resolution and simplify equivalent serializer
  initialization so strict static analysis remains clean.
- Run Java interoperability, official XSTS conformance, and reference
  benchmarks through the root gate using one digest-pinned, network-isolated
  Eclipse Temurin container instead of relying on host Java.
- Separate official XSTS conformance from JAXP differential interoperability
  so both results remain attributable.
- Use the repository-pinned current `apidiff` revision for the canonical API
  compatibility gate.

### Fixed

- Preserve root confinement for platform-native file URIs and accept resources
  whose size exactly matches the configured byte limit.
- Reject simple types without a restriction, list, or union during parsing
  instead of returning a document that deterministic serialization rejects.
- Propagate resolver file-close failures without discarding read failures and
  verify differential-corpus manifest cleanup.
- Bound Unicode range-table expansion before iteration so malformed or
  corrupted tables fail closed instead of amplifying work.

### Added

- Add a canonical, evidence-linked specification decision register covering
  the supported feature line, source precedence, XSTS, secure XML handling,
  namespace identity, regex, XPath, value spaces, serialization, and limits.
- Add module-local MIT license metadata for clean consumer and supply-chain
  tooling.
- Establish the pinned XML Schema 1.0 specification and evidence matrix.
- Add a pinned, fail-closed public API compatibility baseline for the complete
  multi-package module.
- Add secure parsing, bounded resolution and compilation, immutable schema
  sets, instance validation, datatype support, deterministic serialization,
  and checked builders.
- Complete the XML Schema 1.0 requirement matrix with executable evidence.
- Add correctness-gated JAXP reference benchmarks and a public `wsdl`
  consumer contract.
