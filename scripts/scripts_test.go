// Package scripts_test checks the repository's shell scripts.
package scripts_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestFetchRefusesWrongChecksum(t *testing.T) {
	dir := t.TempDir()
	// Stands in for curl and delivers something other than the pinned archive.
	fake := "#!/bin/sh\nwhile [ \"$1\" != -o ]; do shift; done\necho tampered >\"$2\"\n"
	if err := os.WriteFile(filepath.Join(dir, "curl"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, platform := range []string{"linux-amd64", "linux-arm64", "darwin-amd64", "darwin-arm64"} {
		dst := filepath.Join(dir, platform)
		cmd := exec.Command("./fetch-rustic.sh", platform, dst)
		cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"))
		out, err := cmd.CombinedOutput()
		if err == nil || !strings.Contains(string(out), "checksum mismatch") {
			t.Errorf("%s: %v, %s; want a checksum mismatch", platform, err, out)
		}
		if _, err := os.Stat(dst); err == nil {
			t.Errorf("%s: the tampered file was installed", platform)
		}
	}
}

func TestScan(t *testing.T) {
	// Split so that this file doesn't trip the scan itself.
	accountID := "4827" + "1059" + "3364"
	for name, c := range map[string]struct {
		file, message string
		rule          string // empty when the scan must pass
	}{
		"clean":                   {"arn:aws:iam::123456789012:root, someone@example.com", "docs: add example", ""},
		"AWS key":                 {"key = AKIA" + "Z7QX4M2NPL6RTVWB", "feat: add key", "aws-access-token"},
		"private key":             {"-----BEGIN RSA " + "PRIVATE KEY-----\n" + strings.Repeat("MIIEpAIBAAKCAQEA7bq1\n", 8) + "-----END RSA " + "PRIVATE KEY-----", "feat: add key", "private-key"},
		"account ID":              {"arn:aws:iam::" + accountID + ":root", "feat: add role", "aws-account-id"},
		"account ID, dashes":      {"4827-" + "1059-" + "3364", "feat: add role", "aws-account-id"},
		"account ID, underscore":  {"account_" + accountID + "_prod", "feat: add role", "aws-account-id"},
		"account ID, letters":     {"id" + accountID + "Prod", "feat: add role", "aws-account-id"},
		"account ID, before hex":  {"x" + accountID + "a", "feat: add role", "aws-account-id"},
		"account ID, second":      {"123456789012_" + accountID, "feat: add role", "aws-account-id"},
		"account ID, allowed":     {accountID + " # gitleaks" + ":allow", "feat: add role", "aws-account-id"},
		"allowed in message":      {"nothing", "feat: use " + accountID + " gitleaks" + ":allow", "aws-account-id"},
		"longer and shorter runs": {accountID + "0 x" + accountID[:11] + "x", "docs: add numbers", ""},
		"inside a hex digest":     {"sha256:9f" + accountID + "ab03", "chore: pin image", ""},
		"account ID in message":   {"nothing", "feat: use " + accountID, "aws-account-id"},
		"email":                   {"someone" + "@" + "mail.test.org", "docs: add contact", "email-address"},
		"agent co-author":         {"nothing", "feat: add file\n\nCo-authored-by: agent <agent@rusticle.rusticle.docker.internal>", ""},
		"other co-author":         {"nothing", "feat: add file\n\nCo-authored-by: agent <other" + "@" + "rusticle.rusticle.docker.internal>", "email-address"},
		"personal path":           {"/Us" + "ers/someone/file", "docs: add path", "personal-path"},
	} {
		t.Run(name, func(t *testing.T) {
			repo := t.TempDir()
			git := func(args ...string) {
				args = append([]string{"-C", repo, "-c", "user.name=Test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false"}, args...)
				if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
					t.Fatalf("git: %v\n%s", err, out)
				}
			}
			git("init", "-q")
			path := filepath.Join(repo, "planted.txt")
			if err := os.WriteFile(path, []byte(c.file+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			git("add", ".")
			git("commit", "-qm", c.message)
			// A value that was removed again is still in the history.
			git("rm", "-q", "planted.txt")
			git("commit", "-qm", "chore: remove file")

			out, err := exec.Command("./scan.sh", repo).CombinedOutput()
			if c.rule == "" {
				if err != nil {
					t.Errorf("a clean repository failed the scan: %v\n%s", err, out)
				}
				return
			}
			if err == nil || !strings.Contains(string(out), c.rule) {
				t.Errorf("scan = %v, want it to report %s\n%s", err, c.rule, out)
			}
		})
	}
}

func TestSimulatePoliciesFailsWhenAKeyCanDoTooMuchOrTooLittle(t *testing.T) {
	dir := t.TempDir()
	// Stand-ins for Terraform and the AWS CLI. The simulator gives every check the same answer.
	fakes := map[string]string{
		"terraform": `#!/bin/sh
case "$*" in
*user_names*) echo '{"backup":"example-writer","restore":"example-reader"}'; exit ;;
esac
echo '{"version":1,"region":"eu-north-1","repositories":[{"class":"GLACIER","hot":"example-hot","cold":"example-cold"}],"settings_bucket":"example-settings"}'
`,
		"aws": `#!/bin/sh
case "$1 $2" in
"sts get-caller-identity") echo 123456789012 ;;
"iam simulate-principal-policy") echo "$*" >>"$CALLS"; echo "$DECISION" ;;
*) echo "unexpected: $*" >&2; exit 1 ;;
esac
`,
	}
	for name, body := range fakes {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for decision, refused := range map[string]string{
		"allowed":      "expected denied, got allowed",
		"implicitDeny": "expected allowed, got implicitDeny",
	} {
		cmd := exec.Command("./simulate-policies.sh")
		calls := filepath.Join(dir, "calls-"+decision)
		cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "DECISION="+decision, "CALLS="+calls)
		out, err := cmd.CombinedOutput()
		if err == nil || !strings.Contains(string(out), refused) {
			t.Errorf("every check %s: %v; want a failure reporting %q\n%s", decision, err, refused, out)
		}
		simulated, _ := os.ReadFile(calls)
		for _, user := range []string{"example-writer", "example-reader"} {
			if !strings.Contains(string(simulated), ":user/"+user+" ") {
				t.Errorf("the policies of %s weren't simulated", user)
			}
		}
		for _, class := range []string{"GLACIER", "STANDARD", "DEEP_ARCHIVE"} {
			if !strings.Contains(string(simulated), "ContextKeyValues="+class+",") {
				t.Errorf("no cold upload was simulated with storage class %s", class)
			}
		}
		for _, object := range []string{"example-hot/data/x", "example-settings/settings"} {
			for class, want := range map[string]string{"": "allowed", "STANDARD": "allowed", "STANDARD_IA": "denied", "GLACIER_IR": "denied", "GLACIER": "denied", "DEEP_ARCHIVE": "denied"} {
				failed := strings.Contains(string(out), "s3:PutObject arn:aws:s3:::"+object+" "+class+": expected "+want)
				if wrong := (want == "allowed") != (decision == "allowed"); failed != wrong {
					t.Errorf("every check %s: an upload to %s with storage class %q, which must be %s, reported as failed: %v", decision, object, class, want, failed)
				}
			}
		}
	}
}

func TestCIRunsEverySectionOfTheS3Check(t *testing.T) {
	names := func(file, pattern string) []string {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		m := regexp.MustCompile(pattern).FindSubmatch(b)
		if m == nil {
			t.Fatalf("%s lists no sections", file)
		}
		list := strings.Fields(strings.ReplaceAll(string(m[1]), ",", " "))
		slices.Sort(list)
		return list
	}
	all := names("check-s3.sh", `(?m)^all="(.*)"$`)
	if ci := names("../.github/workflows/checks.yml", `(?m)^ +sections: \[(.*)\]$`); !slices.Equal(ci, all) {
		t.Errorf("CI runs %q, want each section once: %q", ci, all)
	}
}
