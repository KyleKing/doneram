package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kyleking/doneram/internal/engine"
	"github.com/kyleking/doneram/internal/locator"
	"github.com/kyleking/doneram/internal/parser"
	"github.com/kyleking/doneram/internal/vulncheck"
)

const doneramPklFixture = `
class Site { file: String; pattern: String; expect: Int(this > 0) = 1 }
class Tool { resolver: String = "nonexistent"; resolverName: String?; sites: Listing<Site> }

tools: Mapping<String, Tool> = new {
  ["jq"] = new {
    sites = new { new Site { file = "conf.toml"; pattern = #"jq = "([\d.]+)""# } }
  }
}
`

func TestRunCheckPklEmptyConfigStillWritesTheSummary(t *testing.T) {
	dir := t.TempDir()
	chdir(t, dir)

	config := "tools: Mapping<String, Any> = new {}\n"
	if err := os.WriteFile(filepath.Join(dir, ".doneram.pkl"), []byte(config), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	out := filepath.Join(dir, "summary.json")

	if err := runApp(t, "check", "--output", out); err != nil {
		t.Fatalf("check: %v", err)
	}

	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if !strings.Contains(string(data), `"has_upgrades": false`) {
		t.Errorf("summary = %s, want has_upgrades false", data)
	}
}

func TestRunCheckPklFailsOnUnresolvedSite(t *testing.T) {
	dir := t.TempDir()
	chdir(t, dir)

	if err := os.WriteFile(filepath.Join(dir, ".doneram.pkl"), []byte(doneramPklFixture), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "conf.toml"), []byte("jq = \"1.7.1\"\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	err := runApp(t, "check")
	if err == nil {
		t.Fatal("check: want an error when a site cannot resolve")
	}
	if !strings.Contains(err.Error(), "1 unresolved") || !strings.Contains(err.Error(), "? jq") {
		t.Fatalf("check: got %v, want an unresolved count naming the site", err)
	}
}

func TestRunCheckWithoutConfigReadsDockerfile(t *testing.T) {
	dir := t.TempDir()
	chdir(t, dir)
	writeDockerfile(t, dir, "Dockerfile")

	if err := runApp(t, "check"); err != nil {
		t.Fatalf("check: %v", err)
	}
}

const doneramPklFixtureWithAfterPatch = `
afterPatch = "./after.sh"
class Site { file: String; pattern: String; expect: Int(this > 0) = 1 }
class Tool { resolver: String = "mise"; resolverName: String?; sites: Listing<Site> }

tools: Mapping<String, Tool> = new {
  ["jq"] = new {
    sites = new { new Site { file = "conf.toml"; pattern = #"jq = "([\d.]+)""# } }
  }
}
`

func TestRunCheckPklApplyPatchesAndRunsAfterPatch(t *testing.T) {
	dir := t.TempDir()
	chdir(t, dir)

	if err := os.WriteFile(filepath.Join(dir, ".doneram.pkl"), []byte(doneramPklFixtureWithAfterPatch), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "conf.toml"), []byte("jq = \"1.0.0\"\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	afterScript := "#!/bin/sh\ntouch after-ran\n"
	if err := os.WriteFile(filepath.Join(dir, "after.sh"), []byte(afterScript), 0o755); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	outputPath := filepath.Join(dir, "summary.json")
	if err := runApp(t, "update", "--min-age", "0", "--output", outputPath); err != nil {
		t.Fatalf("update: %v", err)
	}

	patched, err := os.ReadFile(filepath.Join(dir, "conf.toml"))
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if strings.Contains(string(patched), "1.0.0") {
		t.Errorf("conf.toml still pins 1.0.0 after --apply: %s", patched)
	}

	if _, err := os.Stat(filepath.Join(dir, "after-ran")); err != nil {
		t.Errorf("afterPatch did not run: %v", err)
	}

	summary, err := os.ReadFile(outputPath)
	if err != nil {
		t.Fatalf("ReadFile(summary): %v", err)
	}
	if !strings.Contains(string(summary), `"has_upgrades": true`) {
		t.Errorf("summary = %s, want has_upgrades: true", summary)
	}
}

func TestRunCheckPklReportsUpgradesWithoutApplying(t *testing.T) {
	dir := t.TempDir()
	chdir(t, dir)

	if err := os.WriteFile(filepath.Join(dir, ".doneram.pkl"), []byte(doneramPklFixtureWithAfterPatch), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "conf.toml"), []byte("jq = \"1.0.0\"\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	outputPath := filepath.Join(dir, "summary.json")
	if err := runApp(t, "check", "--output", outputPath); err != nil {
		t.Fatalf("check: %v", err)
	}

	unpatched, err := os.ReadFile(filepath.Join(dir, "conf.toml"))
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if !strings.Contains(string(unpatched), "1.0.0") {
		t.Errorf("conf.toml was patched without --apply: %s", unpatched)
	}

	summary, err := os.ReadFile(outputPath)
	if err != nil {
		t.Fatalf("ReadFile(summary): %v", err)
	}
	if !strings.Contains(string(summary), `"has_upgrades": true`) {
		t.Errorf("summary = %s, want has_upgrades: true", summary)
	}
}

func TestRunCheckPklFailsOnMatchCountMismatch(t *testing.T) {
	dir := t.TempDir()
	chdir(t, dir)

	if err := os.WriteFile(filepath.Join(dir, ".doneram.pkl"), []byte(doneramPklFixture), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "conf.toml"), []byte("jq = \"v1.7.1\"\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	if err := runApp(t, "check"); err == nil {
		t.Error("check should fail when a site's match count disagrees with expect")
	}
}

func TestSummarizeSite_Vulnerabilities(t *testing.T) {
	held := parser.ParsePattern("#.#.#")
	held.Ceiling = "2.30.0"
	held.HoldReason = "breaking changes"

	result := engine.SiteResult{
		Site: engine.Site{
			Tool:       "requests",
			Locator:    locator.Locator{Resolver: "pypi"},
			Constraint: held,
		},
		Matches: []locator.Match{{Value: "2.19.0"}},
		Latest:  "2.30.0",
	}
	vuln := vulncheck.Result{
		Findings: []vulncheck.Finding{
			{Package: "requests", ID: "GHSA-9hjg-9r4m-mvj7", Severity: "MODERATE", URL: "https://osv.dev/vulnerability/GHSA-9hjg-9r4m-mvj7", Fixed: "2.32.4"},
		},
		PatchedVersion: "2.32.4",
		HeldVulnerable: true,
	}

	summary := summarizeSite(result, vuln)

	if !summary.HeldVulnerable {
		t.Error("HeldVulnerable = false, want true")
	}
	if summary.PatchedVersion != "2.32.4" {
		t.Errorf("PatchedVersion = %q, want 2.32.4", summary.PatchedVersion)
	}
	if len(summary.Vulnerabilities) != 1 || summary.Vulnerabilities[0].ID != "GHSA-9hjg-9r4m-mvj7" {
		t.Errorf("Vulnerabilities = %+v, want one finding for GHSA-9hjg-9r4m-mvj7", summary.Vulnerabilities)
	}
}

func TestSummarizeSite_NoVulnerabilitiesLeavesFieldsEmpty(t *testing.T) {
	result := engine.SiteResult{
		Site:    engine.Site{Tool: "jq"},
		Matches: []locator.Match{{Value: "1.7.1"}},
		Latest:  "1.7.1",
	}

	summary := summarizeSite(result, vulncheck.Result{})

	if summary.Vulnerabilities != nil || summary.PatchedVersion != "" || summary.HeldVulnerable {
		t.Errorf("summary = %+v, want zero-value vulnerability fields for a non-vulnerable site", summary)
	}
}

func TestBehindSiteIsReportedAndNeverPatched(t *testing.T) {
	result := engine.SiteResult{
		Site: engine.Site{
			Tool:    "doneram-schema",
			Locator: locator.Locator{Glob: ".doneram.pkl", Resolver: "github-release"},
		},
		Matches: []locator.Match{{Value: "0.6.1"}},
		Behind:  "0.5.1",
	}

	if siteNeedsPatch(result) {
		t.Error("siteNeedsPatch = true, want a pin newer than the resolved release left alone")
	}
	want := "· doneram-schema: kept at 0.6.1, the newest eligible release (0.5.1) is older"
	if got := siteHeadline(result); got != want {
		t.Errorf("siteHeadline = %q, want %q", got, want)
	}
	summary := summarizeSite(result, vulncheck.Result{})
	if summary.Behind != "0.5.1" || summary.Latest != "" || summary.Compare != "" {
		t.Errorf("summary = %+v, want behind 0.5.1 with no latest or compare link", summary)
	}
}

func TestUpdateReportsAMiseLockThatCannotMove(t *testing.T) {
	dir := t.TempDir()
	chdir(t, dir)
	config := `discover = false
class Site { file: String; pattern: String; expect: Int(this > 0) = 1 }
class Tool { resolver: String = "mise"; resolverName: String?; sites: Listing<Site> }
tools: Mapping<String, Tool> = new {
  ["pkl"] = new { sites = new { new Site { file = "mise.toml"; pattern = #"pkl = "([\d.]+)""# } } }
}
`
	for name, body := range map[string]string{".doneram.pkl": config, "mise.toml": "[tools]\npkl = \"0.32.1\"\n", "mise.lock": ""} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	bin := t.TempDir()
	script := "#!/bin/sh\n[ \"$1\" = lock ] || { echo 0.33.1; exit 0; }\necho 'mise ERROR failed to resolve pkl@0.33.1 for macos-x64; refusing to replace locked version(s) 0.32.1' >&2\nexit 1\n"
	if err := os.WriteFile(filepath.Join(bin, "mise"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	err := runApp(t, "update", "--min-age", "0")
	if err == nil || !strings.Contains(err.Error(), "✗ mise lock pkl") || !strings.Contains(err.Error(), "refusing to replace locked version(s) 0.32.1") {
		t.Fatalf("update: got %v, want the failure to name the lock and carry mise's own refusal", err)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "mise.toml")); !strings.Contains(string(got), "0.33.1") {
		t.Errorf("mise.toml = %s, want the bump applied", got)
	}
}
