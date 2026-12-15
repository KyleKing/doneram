## v3.2.4 (2026-12-15)

### Fix

- **manifest**: run Go upgrades under the toolchain the go directive names

## v3.2.3 (2026-12-15)

### Fix

- **manifest**: hold back Go modules that need a newer go instead of raising the directive

## v3.2.2 (2026-12-02)

### Fix

- **locator**: patch line-anchored pins that Find matches per line

## v3.2.1 (2026-12-02)

### Fix

- **goreleaser**: clear only the quarantine attribute in the Homebrew cask

## v3.2.0 (2026-12-01)

### Feat

- **cli**: relock mise.lock after a mise tool bump and report why it cannot
- **httpclient**: cache GitHub responses by ETag and stop at a quota reserve

### Fix

- **cli**: read the base pin through symlinked temp paths in explain
- **discover**: move the doneram action's version input with its ref
- **resolver**: report the release --min-age withheld beside an up to date verdict
- **cli**: fail the run when a template's files cannot be listed and name each failure

## v3.1.1 (2026-11-29)

### Fix

- use postflight_steps in the Homebrew cask

## v3.1.0 (2026-11-21)

### Feat

- resolve AMIs, SSM parameters, and GKE versions, and pin private cloud images (#24)

## v3.0.0 (2026-11-21)

### BREAKING CHANGE

- check and update drop --file/-f, --skip-build, and
--skip-healthcheck, and check drops --apply (use update). Set
`validate = "docker build ."` to build after an image bump.

### Feat

- run Dockerfile directives through the main engine (#23)

## v2.0.2 (2026-11-21)

### Fix

- link compares through real tags, and finish cooldown and history coverage (#22)

## v2.0.1 (2026-11-21)

### Fix

- list each pinned line once in doneram explain, and read template rules first (#21)

## v2.0.0 (2026-11-21)

### BREAKING CHANGE

- the GitHub clone/push/PR mode is gone, with --org,
--repo, --repos-file, --close-stale, --workdir, --dry-run, --author,
--min-age, and examples/fleet.yml.

### Feat

- add doneram explain and agent skills to finish failing and review bumps (#20)

## v1.0.0 (2026-11-21)

### BREAKING CHANGE

- the GitHub clone/push/PR mode is gone, with --org,
--repo, --repos-file, --close-stale, --workdir, --dry-run, --author,
--min-age, and examples/fleet.yml.

### Feat

- make doneram fleet run over local checkouts (#19)

## v0.22.0 (2026-11-21)

### Feat

- infer end of life from release history when endoflife.date has no entry (#18)

## v0.21.0 (2026-11-21)

### Feat

- leave template-maintained pins to the template and trust your own templates (#17)

## v0.20.0 (2026-11-21)

### Feat

- add doneram fleet to cover many repos from one run (#16)

## v0.19.0 (2026-11-21)

### Feat

- discover Terraform provider and module pins, and copier template drift (#15)

## v0.18.0 (2026-11-21)

### Feat

- report end of life for managed AWS versions and GitHub API versions (#14)

## v0.17.0 (2026-11-21)

### Feat

- raise declared floors to the locked version and relock (#13)

## v0.16.0 (2026-11-21)

### Feat

- grade library majors by their release notes and check provenance (#12)

## v0.15.0 (2026-11-21)

### Feat

- split updates into one PR per group, and bisect validate failures (#11)

## v0.14.0 (2026-11-21)

### Feat

- report end of life for runtimes, images, runners, and models (#10)

## v0.13.0 (2026-11-21)

### Feat

- pin container images by digest and refresh digests on update (#9)

## v0.12.0 (2026-11-21)

### Feat

- pin floating action tags and mise prefixes (#8)

## v0.11.0 (2026-11-21)

### Feat

- scan lockfiles for vulnerable transitive dependencies (#7)

## v0.10.0 (2026-11-21)

### Feat

- submit pins to GitHub's dependency graph (#6)

## v0.9.0 (2026-11-21)

### Feat

- never propose a withdrawn version and flag a withdrawn pin (#5)

## v0.8.0 (2026-11-21)

### Feat

- distinct exit codes and a --fail-on-vuln CVE gate (#4)

## v0.7.0 (2026-11-21)

### Feat

- discover pins, fast-track CVE fixes, and grade major action bumps

### Fix

- keep pin precision and read CI's Go version from go.mod
- **engine**: never propose a version older than the pin

## v0.6.1 (2026-11-13)

### Fix

- **release**: run the pkl packaging hook without a shell

## v0.6.0 (2026-11-13)

### Feat

- **action**: checksum-verify the release binary and install pkl when absent
- publish the config schema as a versioned pkl package

## v0.5.1 (2026-11-11)

### Fix

- **ghcr**: fetch the anonymous pull token and follow tag-list pages

## v0.5.0 (2026-11-11)

### Feat

- **eol**: report the end-of-life date of each pin's release cycle

## v0.4.0 (2026-09-03)

### Feat

- **resolver**: hold back releases younger than --min-age
- **osv**: cover GitHub Action pins by evaluating advisory ranges locally
- **cli**: collapse repeated site verdicts into one line per tool
- **cli**: link a compare diff for each updated GitHub pin
- **cli**: add --fail-on-drift and document the config-path flags
- **cli**: add --config and --only, and honor --format json on the config path
- **httpclient**: pace requests per host and fail fast on a spent quota

### Fix

- **engine**: drop the resolver-kind param lookupWith never varies
- **resolver**: stop the tags fallback from returning a release the cooldown held
- **cli**: count only the tools a run actually checked
- **cli**: draw a fresh GITHUB_OUTPUT heredoc delimiter per run

### Perf

- resolve sites concurrently and answer each question once

## v0.3.2 (2026-09-01)

### Fix

- guard the PR step on a string so an empty output cannot throw

## v0.3.1 (2026-09-01)

### Fix

- write the JSON summary for a config that declares no tools

## v0.3.0 (2026-09-01)

### Feat

- patch a file from a command resolver's latest version
- take one or more matches when a site declares no count

## v0.2.3 (2026-09-01)

### Fix

- fail the run when a site cannot resolve or patch

## v0.2.2 (2026-08-31)

### Fix

- **scripts**: generate the tap deploy key inside 1Password

## v0.2.1 (2026-08-31)

### Fix

- satisfy golangci-lint (gofmt, errcheck, staticcheck)

## v0.2.0 (2026-08-31)

### Feat

- track doneram's own pins in .doneram.pkl
- add composite action for pinned doneram installs
- add goreleaser config for cross-platform binaries
- **config**: let a tool override the default #.#.# constraint pattern
- **locator**: match a pattern across a window of consecutive lines
- **cli**: surface vulnerability findings in doneram check
- **vulncheck**: join OSV and image-scan findings onto resolved sites
- **vulnscan**: shell out to trivy or grype for image layer findings
- **osv**: add OSV.dev batch vulnerability client
- **resolver**: add GitHub Action tag-to-SHA resolver
- **cli**: patch pkl config sites in place with --apply
- **resolver**: add CDNJS resolver
- **resolver**: add GitHub release and branch resolvers
- **resolver**: add mise resolver
- **parser,engine**: add hold ceilings and command-resolver sites
- **cli**: report via locators when a repo has .doneram.pkl
- **locator**: load pkl config into locator sites
- **locator**: add locator matching and patch primitives
- improve logging/error handling and add http-based resolvers
- add batch processing
- expand resolvers and reporting
- add basic updater
- implement initial resolvers and tests
- init doner

### Fix

- **resolver**: fall back to tags when a repo has no GitHub Releases
- **resolver**: pick the highest matching release, not the first listed
- **cli**: report has_upgrades from detected drift, not only applied patches
- **ci**: migrate golangci-lint to the v2 config schema
- golangci-lint failures (#1)

### Refactor

- **parser**: compile doneram directives into locators
- **locator**: split resolver orchestration into internal/engine
- rename doner to doneram
