//go:build s3

// scripts/check-s3.sh runs this like connection_s3_test.go.
package service_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestBackupWithRealPolicies leaves a repository with two snapshots for the script to look at.
func TestBackupWithRealPolicies(t *testing.T) {
	dir := os.Getenv("RUSTICLE_S3_TEST")
	block, err := os.ReadFile(filepath.Join(dir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	line, err := os.ReadFile(filepath.Join(dir, "keys/backup"))
	if err != nil {
		t.Fatal(err)
	}
	key := strings.Fields(string(line))
	o := withSources(t, options(t.TempDir(), newClock()), "documents/a")
	o.AWSEndpoint = os.Getenv("AWS_ENDPOINT_URL")
	i := start(t, o).claim(t)
	if u := i.connect(t, "/api/connection", body{"settingsBlock": string(block), "keyId": key[0], "secretKey": key[1]}); !u[len(u)-1].Passed {
		t.Fatalf("connect = %+v", u[len(u)-1])
	}
	_, res := i.download(t, "")
	i.confirmKit(t, res)
	i.createPlan(t, plan{Name: "Documents", Folders: []string{filepath.Join(o.SourceDir, "documents")}, StorageClass: "DEEP_ARCHIVE"})
	for range 2 { // the first makes the repository
		if r := i.backUp(t, 1); r.Result != "succeeded" || r.Snapshot == "" {
			t.Fatalf("run = %+v", r)
		}
		files(t, o.SourceDir, "documents/b")
	}
	if u := i.connect(t, "/api/connection/test", nil); u[len(u)-1].states() != "passed passed passed passed" {
		t.Errorf("test with archived data = %+v", u[len(u)-1])
	}
}
