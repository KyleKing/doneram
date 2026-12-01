package cli

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/kyleking/doneram/internal/actionrisk"
	"github.com/kyleking/doneram/internal/changelog"
	"github.com/kyleking/doneram/internal/config"
	"github.com/kyleking/doneram/internal/copier"
	"github.com/kyleking/doneram/internal/discover"
	"github.com/kyleking/doneram/internal/engine"
	"github.com/kyleking/doneram/internal/eol"
	"github.com/kyleking/doneram/internal/harden"
	"github.com/kyleking/doneram/internal/httpclient"
	"github.com/kyleking/doneram/internal/locator"
	"github.com/kyleking/doneram/internal/manifest"
	"github.com/kyleking/doneram/internal/osv"
	"github.com/kyleking/doneram/internal/provenance"
	"github.com/kyleking/doneram/internal/resolver"
	"github.com/kyleking/doneram/internal/vulncheck"
	"github.com/kyleking/doneram/internal/vulnscan"
)

const doneramConfigName = ".doneram.pkl"

// findDoneramConfig resolves the config path, preferring an explicit
// --config over the .doneram.pkl in the current directory, which `check`
// itself prefers over the default ./Dockerfile per doneram.md.
func findDoneramConfig(explicit string) (string, bool) {
	name := doneramConfigName
	if explicit != "" {
		name = explicit
	}
	info, err := os.Stat(name)
	if err != nil || info.IsDir() {
		return "", false
	}
	return name, true
}

// pklSummary is the JSON summary contract a scheduled workflow reads: enough
// to decide whether to open a PR and to write its title and body.
type pklSummary struct {
	HasUpgrades bool             `json:"has_upgrades"`
	Title       string           `json:"title"`
	Body        string           `json:"body"`
	Results     []pklSiteSummary `json:"results"`
	// Lockfiles holds the vulnerable packages lockfiles resolve, raised
	// in place when the run applies.
	Lockfiles []pklLockSummary `json:"lockfiles,omitempty"`
	// Hardened holds floating references (actions by tag, mise prefixes),
	// pinned in place when the run applies.
	Hardened []pklHardenSummary `json:"hardened,omitempty"`
	// Lifecycle holds references past or nearing end of life, found with
	// no config. They are reported, never changed.
	Lifecycle []pklLifecycleSummary `json:"lifecycle,omitempty"`
	// Manifests holds the projects whose locks were upgraded within their
	// declared ranges and whose declared floors were raised to match.
	Manifests []pklManifestSummary `json:"manifests,omitempty"`
	// Templates holds projects behind their copier template's newest
	// release, updated with `copier update` when the run applies.
	Templates []pklTemplateSummary `json:"templates,omitempty"`
	// Groups splits the changes into one pull request each; see pklGroup.
	Groups []pklGroup `json:"groups,omitempty"`
	// Validation is the output of a validate failure no single bump
	// explains, shown on the updates pull request.
	Validation string `json:"validation,omitempty"`
}

type pklSiteSummary struct {
	Tool    string `json:"tool"`
	Current string `json:"current,omitempty"`
	Latest  string `json:"latest,omitempty"`
	Behind  string `json:"behind,omitempty"`
	// Yanked is the registry's reason the pinned version was withdrawn.
	Yanked      string `json:"yanked,omitempty"`
	Updated     bool   `json:"updated"`
	needsUpdate bool
	Held        string `json:"held,omitempty"`
	Detail      string `json:"detail,omitempty"`
	Compare     string `json:"compare,omitempty"`
	Error       string `json:"error,omitempty"`
	// Skipped says why the site was not checked here (no cloud CLI or
	// credentials for its resolver).
	Skipped         string           `json:"skipped,omitempty"`
	Vulnerabilities []pklVulnSummary `json:"vulnerabilities,omitempty"`
	PatchedVersion  string           `json:"patchedVersion,omitempty"`
	HeldVulnerable  bool             `json:"heldVulnerable,omitempty"`
	// Security is set when the proposed version clears the pin's
	// advisories; WaivedMinAge when it was taken ahead of --min-age.
	Security     bool `json:"security,omitempty"`
	WaivedMinAge bool `json:"waivedMinAge,omitempty"`
	// Risk grades a major action bump against how the workflow uses it:
	// "safe", "review", or "breaking". Empty when there is no major bump
	// to judge.
	Risk string `json:"risk,omitempty"`
	// Provenance says how the proposed release's build story differs from
	// the current one's; set, it sends the bump to a review PR even when it
	// fixes an advisory, since a rushed "fix" is how a hijack ships.
	Provenance string         `json:"provenance,omitempty"`
	RiskNotes  []string       `json:"riskNotes,omitempty"`
	EOL        *pklEOLSummary `json:"eol,omitempty"`
}

// pklEOLSummary is the end-of-life date of the cycle a site's current pin
// belongs to. Date is empty while endoflife.date publishes none.
type pklEOLSummary struct {
	Product  string `json:"product"`
	Cycle    string `json:"cycle"`
	Date     string `json:"date,omitempty"`
	DaysLeft *int   `json:"daysLeft,omitempty"`
}

// pklVulnSummary is one advisory found for a site's pin, whether from OSV
// or an image layer scan.
type pklVulnSummary struct {
	Package  string `json:"package,omitempty"`
	ID       string `json:"id"`
	Severity string `json:"severity,omitempty"`
	URL      string `json:"url,omitempty"`
	Fixed    string `json:"fixed,omitempty"`
}

// runCheckPkl loads a repo's .doneram.pkl and reports on every site it
// declares, routing each through the same locator/resolver engine a
// Dockerfile directive compiles into. With apply set, a site whose latest
// version disagrees with what's on disk is patched in place and afterPatch
// runs once if anything changed.
// pklRun is one invocation of the config path: which config, whether to
// patch, where the summary goes, and how much of it to run. Only names the
// tools to run, empty meaning all of them.
type pklRun struct {
	// path is the config, empty for a repo with none, which checks only
	// what discovery finds in the working directory.
	path    string
	apply   bool
	output  string
	workers int
	only    []string
	format  string
	// failOnDrift turns an out-of-date pin into a non-zero exit, for a CI
	// job that goes red rather than opening a pull request.
	failOnDrift bool
	// failOnVuln turns a pin with a known advisory still on disk into a
	// non-zero exit, for a CI gate that blocks on CVEs.
	failOnVuln bool
	// snapshot, when set, is where a GitHub dependency submission snapshot
	// of the pins on disk is written.
	snapshot string
	// eol overrides the endoflife.date client, nil meaning the public API.
	eol *eol.Client
	// osv overrides the OSV client, nil meaning the public API.
	osv *osv.Client
	// templateSource overrides how a copier template's files are listed,
	// nil meaning the GitHub API.
	templateSource copier.Source
	// templateReleases overrides how a copier template's newest release is
	// found, nil meaning GitHub releases.
	templateReleases resolver.Resolver
	// pin overrides how floating references are pinned, nil meaning the
	// GitHub API and mise.
	pin harden.Resolver
	// failOnUnpinned turns a floating reference left on disk into a
	// non-zero exit.
	failOnUnpinned bool
	// failOnEOL turns a reference past its end of life into a non-zero
	// exit.
	failOnEOL bool
	// group, read from a plan run's summary, narrows an apply to one pull
	// request's changes. Nil applies everything and plans the groups.
	group *pklGroup
	// resolvers overrides resolver kinds in the registry, so a test can
	// answer without the network.
	resolvers map[string]resolver.Resolver
	// dir is the repo a run with no config checks, empty meaning the
	// working directory. Set, command-backed tools also run from the
	// config's directory: a fleet run checks many repos at once from one
	// process, so the working directory cannot stand in for the repo.
	dir string
	// log receives the running commentary in place of stdout, so
	// concurrent runs do not interleave theirs.
	log io.Writer
	// collect receives the finished summary in place of every write emit
	// makes (stdout, --output, $GITHUB_OUTPUT), which belong to a single
	// repo's run and not to a fleet run calling this for many.
	collect func(pklSummary)
}

// extras reports whether this run applies the changes that are not one
// tool's bump: always, unless it is narrowed to a group without them.
func (r pklRun) extras() bool {
	return len(r.only) == 0 && (r.group == nil || r.group.Extras)
}

// report is the running commentary. The json format keeps stdout clean for
// the summary, so its writes go nowhere.
type report struct{ w io.Writer }

func (r report) printf(format string, a ...any) {
	_, _ = fmt.Fprintf(r.w, format, a...)
}

// failureLog passes the commentary through and keeps each line that reports
// a failure, so the final error names what failed and why.
type failureLog struct {
	w     io.Writer
	mu    sync.Mutex
	lines []string
}

func (f *failureLog) Write(p []byte) (int, error) {
	f.mu.Lock()
	for _, line := range strings.Split(string(p), "\n") {
		if strings.HasPrefix(line, "✗ ") || strings.HasPrefix(line, "? ") {
			f.lines = append(f.lines, line)
		}
	}
	f.mu.Unlock()
	return f.w.Write(p)
}

func (f *failureLog) list() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var b strings.Builder
	for _, line := range f.lines {
		b.WriteString("\n  " + line)
	}
	return b.String()
}

func (r pklRun) out() report {
	if r.log != nil {
		return report{r.log}
	}
	if r.format == "json" {
		return report{io.Discard}
	}
	return report{os.Stdout}
}

func runCheckPkl(ctx context.Context, run pklRun) error {
	path := run.path
	apply := run.apply
	outputPath := run.output
	failures := &failureLog{w: run.out().w}
	out := report{failures}
	cfg := &config.Config{}
	baseDir := "."
	if run.dir != "" {
		baseDir = run.dir
	}
	if path != "" {
		loaded, err := config.Load(path)
		if err != nil {
			return &ExitError{Code: ExitConfig, Err: fmt.Errorf("loading %s: %w", path, err)}
		}
		cfg = loaded
		baseDir = filepath.Dir(path)
	} else {
		path = "this repo"
	}
	baseDir, err := filepath.Abs(baseDir)
	if err != nil {
		return fmt.Errorf("resolving %s: %w", path, err)
	}

	// Floating references are pinned before discovery reads the repo, so
	// what they become is checked like any other pin in the same run.
	// Files a copier template maintains are left to the template: their
	// pins move in its next release and arrive through `copier update`.
	var owned map[string]string
	if cfg.DiscoverEnabled() {
		src := run.templateSource
		if src == nil {
			src = copier.GitHubSource{Client: httpclient.New(httpclient.DefaultConfig())}
		}
		if owned, err = templateOwnership(ctx, baseDir, src); err != nil {
			return &ExitError{Code: ExitUnresolved, Err: err}
		}
	}

	var hardened []pklHardenSummary
	var hardenFailures int
	if cfg.DiscoverEnabled() && run.extras() {
		hardened, hardenFailures, err = hardenRepo(ctx, out, baseDir, apply, run.pin, owned)
		if err != nil {
			return fmt.Errorf("pinning floating references: %w", err)
		}
	}

	// A template update comes first: it can rewrite pins, and those are
	// then checked like any other.
	var templates []pklTemplateSummary
	var templateFailures int
	if cfg.DiscoverEnabled() && run.extras() {
		releases := run.templateReleases
		if releases == nil {
			releases = resolver.NewGitHubReleaseResolver(httpclient.New(httpclient.DefaultConfig()))
		}
		templates, templateFailures = checkTemplates(ctx, out, baseDir, apply, releases, cfg.TrustTemplates)
	}

	all := cfg.Sites(baseDir)
	if cfg.DiscoverEnabled() {
		found, err := discover.Sites(baseDir)
		if err != nil {
			return fmt.Errorf("discovering pins: %w", err)
		}
		found = leaveToTemplates(out, owned, found)
		if all, err = discover.Merge(all, found, cfg.Ignore); err != nil {
			return fmt.Errorf("discovering pins: %w", err)
		}
	}

	sites, err := selectSites(all, run.only)
	if err != nil {
		return &ExitError{Code: ExitConfig, Err: err}
	}
	if run.dir != "" {
		for i := range sites {
			sites[i].Dir = baseDir
		}
	}

	httpClient := httpclient.New(httpclient.DefaultConfig())
	osvClient := run.osv
	if osvClient == nil {
		osvClient = osv.New(httpClient)
	}

	// Lockfiles are scanned whole or not at all, so a run narrowed to some
	// tools with --only leaves them out.
	var locks []pklLockSummary
	var lockErrors int
	if cfg.LockfilesEnabled() && run.extras() {
		locks, err = scanLockfiles(ctx, baseDir, osvClient)
		if err != nil {
			out.printf("? lockfiles: %v\n", err)
			lockErrors++
		}
	}
	// With nothing to pin the run still goes on: lockfiles, image digests,
	// and end-of-life references need no site.
	if len(sites) == 0 {
		out.printf("%s declares no tools and has no discoverable pins\n", path)
	}
	registry := resolver.Registry(httpClient)
	for kind, r := range run.resolvers {
		registry[kind] = r
	}
	lookup := func(kind string) (resolver.Resolver, bool) {
		r, ok := registry[kind]
		return r, ok
	}

	results := engine.RunSites(ctx, sites, lookup, engine.WithWorkers(run.workers))
	// The snapshot records what is on disk now, before any patch, which
	// is what the commit it names actually pins.
	if run.snapshot != "" {
		if err := writeSnapshot(ctx, run.snapshot, baseDir, results); err != nil {
			return &ExitError{Code: ExitConfig, Err: err}
		}
	}

	scanner, _ := vulnscan.Detect()
	vulnResults := vulncheck.Check(ctx, results, osvClient, scanner)
	security := applySecurityFixes(ctx, results, vulnResults, lookup)
	risks := assessRisks(ctx, results, actionrisk.New(httpClient))
	assessLibraryRisks(ctx, results, risks, changelog.New(httpClient), baseDir)
	provenanceNotes := checkProvenance(ctx, results, provenance.New(httpClient))

	eolClient := run.eol
	if eolClient == nil {
		eolClient = eol.New(httpClient)
	}
	now := time.Now()

	miseBumps := map[string][]string{}
	var mismatches, unresolved, patchFailures int
	var patchedAny bool
	summary := pklSummary{Results: make([]pklSiteSummary, 0, len(results))}
	// patchedLines are the file:line spots this run rewrote, so a group
	// without extras refreshes only the digests its own bumps touched.
	patchedLines := map[string]bool{}

	// A plan run with a validate command keeps the tree as it stands
	// before any bump, so bisection can replay subsets of them.
	validating := apply && run.group == nil && cfg.Validate != ""
	var snapshot string
	if validating {
		if snapshot, err = gitSnapshot(ctx, baseDir); err != nil {
			out.printf("? validate: %v; a failure will not be bisected\n", err)
		}
	}

	headlines := make([]string, len(results))
	for i, result := range results {
		headlines[i] = siteHeadline(result)
	}

	for i, result := range results {
		vuln := vulnResults[i]
		repeats := 0
		if i > 0 && headlines[i-1] == headlines[i] {
			repeats = -1
		} else {
			for j := i + 1; j < len(results) && headlines[j] == headlines[i]; j++ {
				repeats++
			}
		}
		if repeats >= 0 {
			reportSiteResult(out, result, vuln, repeats)
		}

		var mismatch *locator.MismatchError
		switch {
		case errors.As(result.Err, &mismatch):
			mismatches++
		case result.Err != nil:
			unresolved++
		}

		siteSummary := summarizeSite(result, vuln)
		siteSummary.Compare = tagLink(ctx, result.Site, siteSummary.Current, siteSummary.Latest, lookup)
		siteSummary.Security = security[i].Fixes
		siteSummary.WaivedMinAge = security[i].Waived
		siteSummary.Risk = string(risks[i].Level)
		siteSummary.RiskNotes = risks[i].Notes
		if note := provenanceNotes[i]; note != "" {
			siteSummary.Provenance = note
			if repeats >= 0 {
				out.printf("    ⚠ provenance: %s\n", note)
			}
		}
		if repeats >= 0 {
			reportSecurity(out, vuln, security[i])
			reportRisk(out, risks[i])
		}
		if result.Err == nil && result.Site.EOL != "" && siteSummary.Current != "" {
			status, err := eolClient.Lookup(ctx, result.Site.EOL, siteSummary.Current)
			if err != nil {
				out.printf("? %s: %v\n", result.Site.Tool, err)
				siteSummary.Error = err.Error()
				unresolved++
			} else {
				siteSummary.EOL = summarizeEOL(status, now)
				if repeats >= 0 {
					out.printf("    %s\n", eolLine(siteSummary.EOL))
				}
			}
		}
		siteSummary.needsUpdate = result.Err == nil && siteNeedsPatch(result)

		if apply && siteSummary.needsUpdate && (run.group == nil || run.group.has(result.Site.Tool)) {
			for _, m := range result.Matches {
				abs, _ := filepath.Abs(m.File)
				patchedLines[fmt.Sprintf("%s:%d", abs, m.Line)] = true
			}
			count, err := patchSite(result)
			if err != nil {
				out.printf("✗ %s: patch failed: %v\n", result.Site.Tool, err)
				siteSummary.Error = err.Error()
				patchFailures++
			} else if count == 0 {
				// Find matched the pin, so a patch that matches nothing is
				// a pattern Find and Patch read differently, not a no-op.
				out.printf("✗ %s: patch matched nothing\n", result.Site.Tool)
				siteSummary.Error = "patch matched nothing"
				patchFailures++
			} else {
				out.printf("  patched %d site(s) for %s\n", count, result.Site.Tool)
				siteSummary.Updated = true
				if result.Site.Locator.Resolver == "mise" {
					dir, tool := filepath.Dir(result.Matches[0].File), cmp.Or(result.Site.ResolverName, result.Site.Tool)
					if !slices.Contains(miseBumps[dir], tool) {
						miseBumps[dir] = append(miseBumps[dir], tool)
					}
				}
				patchedAny = true
			}
		}

		summary.Results = append(summary.Results, siteSummary)
	}

	tools := make(map[string]bool, len(sites))
	for _, s := range sites {
		tools[s.Tool] = true
	}
	out.printf("\nChecked %d site(s) across %d tool(s)\n", len(results), len(tools))

	reportLockFindings(out, locks)
	if apply {
		patchFailures += relockMise(ctx, out, miseBumps)
		if n := applyLockFixes(ctx, out, locks); n > 0 {
			patchFailures += n
		}
		for _, l := range locks {
			patchedAny = patchedAny || l.Updated
		}
	}
	summary.Lockfiles = locks
	unresolved += lockErrors

	// Declared ranges: a new major outside one is a review row in every
	// run, applied only by its own group; the lock upgrade and floor sync
	// travel with the other extras. Like lockfiles, they are whole-repo, so
	// --only leaves them out.
	var resync func(report)
	if cfg.ManifestsEnabled() && len(run.only) == 0 {
		projects, err := manifest.Find(baseDir)
		if err != nil {
			out.printf("? manifests: %v\n", err)
			unresolved++
		}
		majors := findManifestMajors(ctx, out, baseDir, projects, lookup)
		rows := majorRows(majors)
		if apply && run.group != nil {
			patchFailures += applyManifestMajors(ctx, out, majors, rows, run.group)
		}
		if apply && run.extras() && len(projects) > 0 {
			var n int
			summary.Manifests, n = syncManifests(ctx, out, baseDir, projects)
			patchFailures += n
			resync = func(r report) { syncManifests(ctx, r, baseDir, projects) }
		}
		for _, r := range rows {
			patchedAny = patchedAny || r.Updated
		}
		for _, m := range summary.Manifests {
			patchedAny = patchedAny || m.Changed
		}
		summary.Results = append(summary.Results, rows...)
	}

	if apply && cfg.DiscoverEnabled() && len(run.only) == 0 {
		// Runs after every patch, so a tag a site just moved gets the
		// digest that matches it.
		var only map[string]bool
		if !run.extras() {
			only = patchedLines
		}
		refreshed, n, err := refreshDigests(ctx, out, baseDir, run.pin, only, owned)
		if err != nil {
			return fmt.Errorf("refreshing image digests: %w", err)
		}
		hardened = append(hardened, refreshed...)
		hardenFailures += n
	}
	summary.Hardened = hardened
	summary.Templates = templates
	patchFailures += templateFailures
	for _, t := range templates {
		patchedAny = patchedAny || t.Updated
	}
	unresolved += hardenFailures

	if cfg.DiscoverEnabled() && run.extras() {
		// A line a config site already checks with its own eol is
		// reported there, once.
		covered := map[string]bool{}
		for _, r := range results {
			if r.Site.EOL == "" {
				continue
			}
			for _, m := range r.Matches {
				abs, _ := filepath.Abs(m.File)
				covered[fmt.Sprintf("%s:%d", abs, m.Line)] = true
			}
		}
		lc, err := checkLifecycle(ctx, out, baseDir, eolClient, now, covered)
		if err != nil {
			return err
		}
		summary.Lifecycle = lc
	}
	if run.extras() {
		// Pins endoflife.date does not cover are judged by their own
		// release history.
		inferred := inferLifecycle(ctx, baseDir, results, lookup, now)
		if len(inferred) > 0 {
			if len(summary.Lifecycle) == 0 {
				out.printf("\nEnd of life:\n")
			}
			for _, s := range inferred {
				printLifecycle(out, s)
			}
			summary.Lifecycle = append(summary.Lifecycle, inferred...)
		}
	}
	for _, h := range hardened {
		patchedAny = patchedAny || h.Updated
	}

	if patchedAny && cfg.AfterPatch != "" {
		if err := runAfterPatch(ctx, out, cfg.AfterPatch, baseDir); err != nil {
			return fmt.Errorf("afterPatch %q: %w", cfg.AfterPatch, err)
		}
	}

	var offenders map[string]string
	if validating && patchedAny {
		offenders, summary.Validation = validateAndBisect(ctx, out, cfg, baseDir, snapshot, results, summary, locks, resync, run.pin, owned)
	}

	finishSummary(&summary)
	if run.group != nil {
		summary.HasUpgrades = patchedAny
		summary.Title, summary.Body = run.group.Title, run.group.Body
	} else {
		buildGroups(&summary, offenders)
	}
	if run.collect != nil {
		run.collect(summary)
	} else if err := run.emit(summary, outputPath); err != nil {
		return err
	}

	if failed := mismatches + unresolved + patchFailures; failed > 0 {
		code := ExitUnresolved
		switch {
		case patchFailures > 0:
			code = ExitPatch
		case mismatches > 0:
			code = ExitMismatch
		}
		return exitf(code,
			"%d failure(s) across %d site(s): %d match-count, %d unresolved, %d patch%s",
			failed, len(results), mismatches, unresolved, patchFailures, failures.list(),
		)
	}

	if run.failOnVuln {
		if n := countVulnerable(summary); n > 0 {
			return exitf(ExitVulnerable, "%d site(s) still pin a version with a known advisory", n)
		}
	}

	if run.failOnUnpinned {
		floating := 0
		for _, h := range summary.Hardened {
			if !h.Updated {
				floating++
			}
		}
		if floating > 0 {
			return exitf(ExitUnpinned, "%d floating reference(s); `doneram pin` pins them", floating)
		}
	}

	if run.failOnEOL {
		past := 0
		for _, l := range summary.Lifecycle {
			if l.Past {
				past++
			}
		}
		for _, r := range summary.Results {
			if r.EOL != nil && r.EOL.DaysLeft != nil && *r.EOL.DaysLeft < 0 {
				past++
			}
		}
		if past > 0 {
			return exitf(ExitEOL, "%d reference(s) are past end of life", past)
		}
	}

	if run.failOnDrift && summary.HasUpgrades {
		return exitf(ExitDrift, "%d pin(s) are out of date", countDrift(summary))
	}

	return nil
}

// countVulnerable counts sites whose pin on disk still has an advisory: a
// security fix proposed but not applied leaves the old version in place.
func countVulnerable(summary pklSummary) int {
	n := 0
	for _, l := range summary.Lockfiles {
		if !l.Updated {
			n++
		}
	}
	return n + countVulnerableSites(summary)
}

func countVulnerableSites(summary pklSummary) int {
	var n int
	for _, s := range summary.Results {
		if len(s.Vulnerabilities) > 0 && (!s.Updated || !s.Security) {
			n++
		}
	}
	return n
}

func countDrift(summary pklSummary) int {
	var n int
	for _, s := range summary.Results {
		if s.Updated || s.needsUpdate {
			n++
		}
	}
	return n
}

// selectSites keeps only the sites whose tool is named in only, and fails
// on a name the config does not declare rather than silently checking
// nothing.
func selectSites(sites []engine.Site, only []string) ([]engine.Site, error) {
	if len(only) == 0 {
		return sites, nil
	}

	wanted := make(map[string]bool, len(only))
	for _, tool := range only {
		wanted[tool] = false
	}

	var kept []engine.Site
	for _, s := range sites {
		if _, ok := wanted[s.Tool]; ok {
			wanted[s.Tool] = true
			kept = append(kept, s)
		}
	}

	var missing []string
	for tool, found := range wanted {
		if !found {
			missing = append(missing, tool)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return nil, fmt.Errorf("no site declares %s", strings.Join(missing, ", "))
	}
	return kept, nil
}

// emit writes the JSON summary to stdout under the json format, on top of
// the file and $GITHUB_OUTPUT writes every format performs.
func (r pklRun) emit(summary pklSummary, outputPath string) error {
	if err := writeSummary(summary, outputPath); err != nil {
		return err
	}
	if r.format != "json" {
		return nil
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(summary)
}

// siteHeadline is the one-line verdict for a site. Sites of the same tool
// that reach the same verdict produce the same headline, which is what lets
// the report collapse them.
func siteHeadline(result engine.SiteResult) string {
	var mismatch *locator.MismatchError
	switch {
	case errors.As(result.Err, &mismatch):
		return fmt.Sprintf("✗ %s (%s): %v", result.Site.Tool, result.Site.Locator.Glob, mismatch)
	case result.Err != nil:
		return fmt.Sprintf("? %s (%s): %v", result.Site.Tool, result.Site.Locator.Glob, result.Err)
	case result.Skipped != "":
		return fmt.Sprintf("· %s: skipped, %s", result.Site.Tool, result.Skipped)
	case result.Behind != "" && len(result.Matches) > 0:
		return fmt.Sprintf("· %s: kept at %s, the newest eligible release (%s) is older", result.Site.Tool, result.Matches[0].Value, result.Behind)
	case result.Latest == "" && len(result.Matches) > 0:
		return fmt.Sprintf("· %s: held at %s, every newer release is inside --min-age", result.Site.Tool, result.Matches[0].Value)
	case len(result.Matches) > 0 && result.Latest != result.Matches[0].Value:
		return fmt.Sprintf("→ %s: %s -> %s", result.Site.Tool, result.Matches[0].Value, result.Latest)
	case result.Held != "":
		return fmt.Sprintf("✓ %s: up to date (%s), but %s", result.Site.Tool, result.Latest, result.Held)
	default:
		return fmt.Sprintf("✓ %s: up to date (%s)", result.Site.Tool, result.Latest)
	}
}

func reportSiteResult(out report, result engine.SiteResult, vuln vulncheck.Result, repeats int) {
	headline := siteHeadline(result)
	if repeats > 0 {
		out.printf("%s (%d more sites)\n", headline, repeats)
	} else {
		out.printf("%s\n", headline)
	}

	var mismatch *locator.MismatchError
	if errors.As(result.Err, &mismatch) {
		for _, c := range mismatch.Candidates {
			out.printf("    candidate: %s:%d -> %s\n", c.File, c.Line, c.Value)
		}
	}

	if hold := result.Site.Constraint; hold != nil && hold.HoldReason != "" {
		out.printf("    held: %s (ceiling <%s)\n", hold.HoldReason, hold.Ceiling)
	}
	if result.Detail != "" {
		out.printf("    %s\n", result.Detail)
	}
	if result.Yanked != "" && len(result.Matches) > 0 {
		out.printf("    ! pinned %s has been withdrawn by the registry: %s\n", result.Matches[0].Value, result.Yanked)
	}

	reportVulnerabilities(out, result, vuln)
}

// reportVulnerabilities prints every advisory found for a site's pin. A
// held pin whose only fix sits above the ceiling is called out explicitly,
// since RunSites already refused to propose that fix as Latest.
func reportVulnerabilities(out report, result engine.SiteResult, vuln vulncheck.Result) {
	if !vuln.Vulnerable() {
		return
	}

	for _, f := range vuln.Findings {
		fixed := f.Fixed
		if fixed == "" {
			fixed = "no known fix"
		}
		out.printf("    ! %s [%s]: %s (fixed: %s) %s\n", f.ID, f.Severity, f.Package, fixed, f.URL)
	}

	switch {
	case vuln.HeldVulnerable:
		out.printf("    held, vulnerable, no fix under the ceiling (minimum patched: %s)\n", vuln.PatchedVersion)
	case vuln.PatchedVersion != "":
		out.printf("    candidates: minimum patched %s, latest matching pattern %s\n", vuln.PatchedVersion, result.Latest)
	}
}

// reportSecurity says plainly when a security fix changed what a site was
// moved to, or why it could not.
func reportSecurity(out report, vuln vulncheck.Result, fix securityFix) {
	switch {
	case fix.Err != nil:
		out.printf("    security: could not pin minimum patched %s: %v\n", vuln.PatchedVersion, fix.Err)
	case fix.Waived:
		out.printf("    security: taking %s, the minimum release clearing %s, ahead of --min-age\n", vuln.PatchedVersion, advisoryIDs(vuln))
	}
}

func reportRisk(out report, a actionrisk.Assessment) {
	if a.Level == "" {
		return
	}
	out.printf("    major bump: %s\n", a.Level)
	for _, n := range a.Notes {
		out.printf("      - %s\n", n)
	}
}

func advisoryIDs(vuln vulncheck.Result) string {
	ids := make([]string, 0, len(vuln.Findings))
	for _, f := range vuln.Findings {
		ids = append(ids, f.ID)
	}
	return strings.Join(ids, ", ")
}

func summarizeSite(result engine.SiteResult, vuln vulncheck.Result) pklSiteSummary {
	s := pklSiteSummary{
		Tool:           result.Site.Tool,
		Latest:         result.Latest,
		Behind:         result.Behind,
		Yanked:         result.Yanked,
		Detail:         result.Detail,
		PatchedVersion: vuln.PatchedVersion,
		HeldVulnerable: vuln.HeldVulnerable,
	}
	if len(result.Matches) > 0 {
		s.Current = result.Matches[0].Value
	}
	if result.Err != nil {
		s.Error = result.Err.Error()
	}
	s.Skipped = result.Skipped
	for _, f := range vuln.Findings {
		s.Vulnerabilities = append(s.Vulnerabilities, pklVulnSummary{
			Package:  f.Package,
			ID:       f.ID,
			Severity: f.Severity,
			URL:      f.URL,
			Fixed:    f.Fixed,
		})
	}
	if hold := result.Site.Constraint; hold != nil && hold.HoldReason != "" {
		s.Held = hold.HoldReason
	}
	return s
}

func summarizeEOL(status eol.Status, now time.Time) *pklEOLSummary {
	s := &pklEOLSummary{Product: status.Product, Cycle: status.Cycle}
	if !status.Date.IsZero() {
		days := status.DaysLeft(now)
		s.Date = status.Date.Format(time.DateOnly)
		s.DaysLeft = &days
	}
	return s
}

func eolLine(s *pklEOLSummary) string {
	switch {
	case s.DaysLeft == nil:
		return fmt.Sprintf("eol: %s %s has no published end-of-life date", s.Product, s.Cycle)
	case *s.DaysLeft < 0:
		return fmt.Sprintf("eol: %s %s reached end of life on %s", s.Product, s.Cycle, s.Date)
	default:
		return fmt.Sprintf("eol: %s %s ends %s (%d days)", s.Product, s.Cycle, s.Date, *s.DaysLeft)
	}
}

// siteNeedsPatch reports whether result found a site whose current value on
// disk disagrees with the resolved latest version. Command sites have
// nothing on disk to patch.
func siteNeedsPatch(result engine.SiteResult) bool {
	if result.Site.Locator.Glob == "" {
		return false
	}
	if result.Latest == "" || len(result.Matches) == 0 {
		return false
	}
	return result.Matches[0].Value != result.Latest
}

// patchSite rewrites every file result.Matches touched, since a site's glob
// may cover more than one file, and returns the total occurrences patched.
func patchSite(result engine.SiteResult) (int, error) {
	seen := make(map[string]bool)
	var total int
	for _, m := range result.Matches {
		if seen[m.File] {
			continue
		}
		seen[m.File] = true

		count, err := locator.Patch(m.File, result.Site.Locator.Pattern, result.Latest)
		if err != nil {
			return total, fmt.Errorf("patching %s: %w", m.File, err)
		}
		total += count
	}
	return total, nil
}

// runAfterPatch runs a repo's afterPatch command from baseDir, the
// directory holding .doneram.pkl, so a relative script path resolves the
// way it does when a developer runs it by hand.
func runAfterPatch(ctx context.Context, out report, command, baseDir string) error {
	cmd := exec.CommandContext(ctx, "sh", "-c", command)
	cmd.Dir = baseDir
	res, err := cmd.CombinedOutput()
	if len(res) > 0 {
		out.printf("\nafterPatch (%s):\n%s\n", command, res)
	}
	if err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(res)))
	}
	return nil
}

func finishSummary(summary *pklSummary) {
	// A tool pinned at several sites yields one summary per site; the
	// reviewer needs one row per distinct move, carrying the strongest
	// risk any of its sites reported.
	type key struct{ tool, current, latest string }
	index := map[key]int{}
	var rows []pklSiteSummary
	for _, s := range summary.Results {
		if !s.Updated && !s.needsUpdate {
			continue
		}
		k := key{s.Tool, s.Current, s.Latest}
		if i, ok := index[k]; ok {
			rows[i] = mergeRow(rows[i], s)
			continue
		}
		index[k] = len(rows)
		rows = append(rows, s)
	}

	lockFixes, pinned, relocked, rerendered := 0, 0, 0, 0
	for _, t := range summary.Templates {
		if t.Updated {
			rerendered++
		}
	}
	for _, m := range summary.Manifests {
		if m.Changed {
			relocked++
		}
	}
	for _, l := range summary.Lockfiles {
		if l.Updated {
			lockFixes++
		}
	}
	for _, h := range summary.Hardened {
		if h.Updated {
			pinned++
		}
	}

	summary.HasUpgrades = len(rows)+lockFixes+pinned+relocked+rerendered > 0
	if !summary.HasUpgrades {
		summary.Title = "chore: no pin updates available"
		summary.Body = "doneram found no pins to update."
		return
	}

	var security, review, routine []pklSiteSummary
	for _, r := range rows {
		switch {
		case r.Provenance != "":
			review = append(review, r)
		case r.Security:
			security = append(security, r)
		case r.Risk == string(actionrisk.Breaking) || r.Risk == string(actionrisk.Review):
			review = append(review, r)
		default:
			routine = append(routine, r)
		}
	}

	switch {
	case len(rows) == 0 && lockFixes == 0 && pinned == 0 && relocked == 0:
		summary.Title = fmt.Sprintf("chore: update %d copier template(s)", rerendered)
	case len(rows) == 0 && lockFixes == 0 && pinned == 0:
		summary.Title = fmt.Sprintf("chore: upgrade dependencies within declared ranges in %d project(s)", relocked)
	case len(rows) == 0 && lockFixes == 0:
		summary.Title = fmt.Sprintf("chore: pin %d floating reference(s)", pinned)
	case len(rows) == 0:
		summary.Title = fmt.Sprintf("fix: raise %d locked package(s) clearing advisories", lockFixes)
	case len(security)+lockFixes > 0:
		summary.Title = fmt.Sprintf("fix: update %d pin(s), %d clearing advisories", len(rows)+lockFixes, len(security)+lockFixes)
	default:
		summary.Title = fmt.Sprintf("chore: update %d pin(s)", len(rows))
	}

	var body strings.Builder
	body.WriteString("Automated pin updates from doneram.\n")
	writeSection(&body, "Security fixes", "Each moves a pin with a published advisory to a release that clears it. "+
		"Rows marked *ahead of --min-age* take the minimum fixed release before the cooldown would have offered it.", security)
	writeSection(&body, "Needs review", "Majors whose release notes or interface change touch something this repo uses, new majors outside a declared dependency range, and releases whose provenance changed.", review)
	writeLockSection(&body, summary.Lockfiles)
	writeTemplateSection(&body, summary.Templates)
	writeManifestSection(&body, summary.Manifests)
	writeHardenSection(&body, summary.Hardened)
	writeLifecycleSection(&body, summary.Lifecycle)
	writeSection(&body, "Updates", "", routine)
	summary.Body = body.String()
}

// mergeRow folds another site of the same move into a row, keeping the
// strongest risk and every distinct note.
func mergeRow(row, s pklSiteSummary) pklSiteSummary {
	row.Security = row.Security || s.Security
	row.WaivedMinAge = row.WaivedMinAge || s.WaivedMinAge
	if row.Provenance == "" {
		row.Provenance = s.Provenance
	}
	if riskRank(s.Risk) > riskRank(row.Risk) {
		row.Risk = s.Risk
	}
	seen := map[string]bool{}
	for _, n := range row.RiskNotes {
		seen[n] = true
	}
	for _, n := range s.RiskNotes {
		if !seen[n] {
			row.RiskNotes = append(row.RiskNotes, n)
			seen[n] = true
		}
	}
	return row
}

func riskRank(r string) int {
	switch actionrisk.Level(r) {
	case actionrisk.Breaking:
		return 3
	case actionrisk.Review:
		return 2
	case actionrisk.Safe:
		return 1
	}
	return 0
}

func writeSection(body *strings.Builder, title, intro string, rows []pklSiteSummary) {
	if len(rows) == 0 {
		return
	}
	fmt.Fprintf(body, "\n### %s\n\n", title)
	if intro != "" {
		fmt.Fprintf(body, "%s\n\n", intro)
	}
	body.WriteString("| Tool | Current | Latest | Notes | Changes |\n")
	body.WriteString("| --- | --- | --- | --- | --- |\n")
	var details []pklSiteSummary
	for _, r := range rows {
		changes := ""
		if r.Compare != "" {
			changes = fmt.Sprintf("[compare](%s)", r.Compare)
		}
		fmt.Fprintf(body, "| `%s` | `%s` | `%s` | %s | %s |\n", r.Tool, r.Current, r.Latest, rowNote(r), changes)
		if len(r.RiskNotes) > 0 {
			details = append(details, r)
		}
	}
	for _, r := range details {
		fmt.Fprintf(body, "\n<details><summary><code>%s</code> major bump: %s</summary>\n\n", r.Tool, r.Risk)
		for _, n := range r.RiskNotes {
			fmt.Fprintf(body, "- %s\n", n)
		}
		body.WriteString("\n</details>\n")
	}
}

func rowNote(r pklSiteSummary) string {
	var parts []string
	if r.Provenance != "" {
		parts = append(parts, "**provenance changed:** "+r.Provenance)
	}
	if r.Security {
		ids := make([]string, 0, len(r.Vulnerabilities))
		for _, v := range r.Vulnerabilities {
			ids = append(ids, v.ID)
		}
		parts = append(parts, "fixes "+strings.Join(ids, ", "))
		if r.WaivedMinAge {
			parts = append(parts, "*ahead of --min-age*")
		}
	}
	if r.Yanked != "" {
		parts = append(parts, "current pin withdrawn: "+r.Yanked)
	}
	switch actionrisk.Level(r.Risk) {
	case actionrisk.Safe:
		parts = append(parts, "major, no change to inputs or outputs used here")
	case actionrisk.Review, actionrisk.Breaking:
		parts = append(parts, "major, "+r.Risk)
	}
	return strings.Join(parts, "; ")
}

// writeSummary writes summary as JSON to outputPath when set, and always
// mirrors has_upgrades, title, and body to $GITHUB_OUTPUT when running in a
// GitHub Actions job, matching the contract the scheduled workflow reads.
func writeSummary(summary pklSummary, outputPath string) error {
	if outputPath != "" {
		data, err := json.MarshalIndent(summary, "", "  ")
		if err != nil {
			return fmt.Errorf("marshaling summary: %w", err)
		}
		if err := os.WriteFile(outputPath, data, 0o644); err != nil {
			return fmt.Errorf("writing %s: %w", outputPath, err)
		}
	}

	outputsFile := os.Getenv("GITHUB_OUTPUT")
	if outputsFile == "" {
		return nil
	}

	f, err := os.OpenFile(outputsFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("opening GITHUB_OUTPUT: %w", err)
	}
	defer func() { _ = f.Close() }()

	if strings.ContainsAny(summary.Title, "\r\n") {
		return fmt.Errorf("summary title contains a newline: %q", summary.Title)
	}

	if _, err := fmt.Fprintf(f, "has_upgrades=%t\n", summary.HasUpgrades); err != nil {
		return fmt.Errorf("writing GITHUB_OUTPUT: %w", err)
	}
	// groups feeds a workflow matrix: one job, and one pull request, per
	// group id. Ids are slugs, so the list is safe on one line.
	ids := make([]string, 0, len(summary.Groups))
	for _, g := range summary.Groups {
		ids = append(ids, g.ID)
	}
	groups, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(f, "groups=%s\n", groups); err != nil {
		return fmt.Errorf("writing GITHUB_OUTPUT: %w", err)
	}
	if err := writeHeredoc(f, "title", summary.Title); err != nil {
		return err
	}
	return writeHeredoc(f, "body", summary.Body)
}

// writeHeredoc emits one $GITHUB_OUTPUT heredoc under a delimiter drawn
// fresh each call, so resolver-supplied text cannot close the block early
// and inject step outputs of its own.
func writeHeredoc(w io.Writer, name, value string) error {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return fmt.Errorf("generating output delimiter: %w", err)
	}
	delim := "DONERAM_" + hex.EncodeToString(buf[:])

	if strings.Contains(value, delim) {
		return fmt.Errorf("%s collides with its output delimiter", name)
	}
	if _, err := fmt.Fprintf(w, "%s<<%s\n%s\n%s\n", name, delim, value, delim); err != nil {
		return fmt.Errorf("writing GITHUB_OUTPUT: %w", err)
	}
	return nil
}
