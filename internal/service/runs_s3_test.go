//go:build s3

// scripts/check-s3.sh runs this like connection_s3_test.go.
package service_test

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/rioam2/rusticle-s3-glacier-backup/internal/service"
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
	admin, err := os.ReadFile(filepath.Join(dir, "keys/admin"))
	if err != nil {
		t.Fatal(err)
	}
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
	checkSettingsCopy(t, i, block, key, strings.Fields(string(admin)))
	if u := i.connect(t, "/api/connection/test", nil); u[len(u)-1].states() != "passed passed passed passed" {
		t.Errorf("test with archived data = %+v", u[len(u)-1])
	}
}

// checkSettingsCopy saves the copy with the backup key, replaces it with the same key as an attacker could, and has an admin hide that.
func checkSettingsCopy(t *testing.T, i *instance, block []byte, key, admin []string) {
	t.Helper()
	var names struct {
		Bucket string `json:"settings_bucket"`
	}
	if err := json.Unmarshal(block, &names); err != nil {
		t.Fatal(err)
	}
	endpoint := os.Getenv("AWS_ENDPOINT_URL")
	as := func(key []string) *s3.Client {
		return s3.New(s3.Options{Region: "eu-north-1", BaseEndpoint: &endpoint, UsePathStyle: true, Credentials: credentials.NewStaticCredentialsProvider(key[0], key[1], "")})
	}
	object := func() string {
		out, err := as(key).GetObject(t.Context(), &s3.GetObjectInput{Bucket: &names.Bucket, Key: new("settings")})
		if err != nil {
			t.Fatal(err)
		}
		defer out.Body.Close()
		data, err := io.ReadAll(out.Body)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	secret := repositoryPasswordOf(t, i)
	holds := func(name string) {
		t.Helper()
		i.waitForCopy(t, "saved")
		text, err := service.OpenSettingsCopy([]byte(object()), secret)
		if err != nil || !strings.Contains(text, `"name":"`+name+`"`) {
			t.Fatalf("copy = %s, %v, want the plan %s", text, err, name)
		}
	}
	holds("Documents")
	i.edit(t, 1, map[string]any{"name": "Papers"})
	holds("Papers")
	if _, err := as(key).PutObject(t.Context(), &s3.PutObjectInput{Bucket: &names.Bucket, Key: new("settings"), Body: strings.NewReader("junk")}); err != nil {
		t.Fatal(err)
	}
	i.edit(t, 1, map[string]any{"name": "Letters"})
	i.waitForCopy(t, "failed")
	if got := object(); got != "junk" {
		t.Errorf("the copy was overwritten with %q", got)
	}
	hide := &s3.DeleteObjectInput{Bucket: &names.Bucket, Key: new("settings")}
	if _, err := as(key).DeleteObject(t.Context(), hide); err == nil || !strings.Contains(err.Error(), "AccessDenied") {
		t.Errorf("the backup key hides the copy: %v", err)
	}
	if _, err := as(admin).DeleteObject(t.Context(), hide); err != nil {
		t.Fatal(err)
	}
	i.edit(t, 1, map[string]any{"name": "Notes"})
	holds("Notes")
}
