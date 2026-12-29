//go:build s3

// scripts/check-s3.sh runs this against a server with the real Terraform configuration and
// key policies. It passes a folder with the settings block and each identity's key.
package service_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestConnectionWithRealPolicies(t *testing.T) {
	dir := os.Getenv("RUSTICLE_S3_TEST")
	read := func(name string) string {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	const pass, limited = "passed passed passed passed", "passed passed failed notRun"
	for identity, want := range map[string]struct{ states, title string }{
		"backup":  {pass, ""}, // it may read "config", which rustic needs to create a repository
		"restore": {"passed failed notRun notRun", "This key can’t use the repositories"},
		"admin":   {limited, "This is not the backup key"},
		// Like the backup key, but each may do one thing more in the cold buckets.
		"deletes": {limited, "This is not the backup key"},
		"thaws":   {limited, "This is not the backup key"},
	} {
		t.Run(identity, func(t *testing.T) {
			o := options(t.TempDir(), newClock())
			o.AWSEndpoint = os.Getenv("AWS_ENDPOINT_URL")
			i := start(t, o).claim(t)
			key := strings.Fields(read("keys/" + identity))
			updates := i.connect(t, "/api/connection", body{"settingsBlock": read("settings.json"), "keyId": key[0], "secretKey": key[1]})
			last := updates[len(updates)-1]
			title := ""
			if last.Problem != nil {
				title = last.Problem.Title
			}
			if last.states() != want.states || title != want.title {
				t.Fatalf("result = %+v, %q", last, title)
			}
			if identity != "backup" {
				return
			}
			// The defaults in terraform/.
			limits := i.send(t, "GET", "/api/connection", nil).Limits
			for name, values := range map[string][]int{"lockDays": {90, 90, 180}, "recoveryDays": {90, 90, 90}, "missedBackupHours": {48}, "massDeletion": {500, 24}} {
				if l := limits[name]; l.Failed || !slices.Equal(l.Values, values) {
					t.Errorf("%s = %+v, want %v", name, l, values)
				}
			}
			// The alarms name the topic, and the key may publish to it.
			if email, _ := i.testAlert(t); email != "" {
				t.Errorf("test alert by email = %q", email)
			}
		})
	}
}
