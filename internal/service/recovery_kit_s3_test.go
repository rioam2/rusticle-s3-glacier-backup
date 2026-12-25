//go:build s3

// scripts/check-kit.sh runs this against the S3 test server.
package service_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"math/rand/v2"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// TestTheKitRestoresEveryStorageClass follows the commands in a new kit and in the sample of
// each format as they are written, with only the <placeholders> filled in.
func TestTheKitRestoresEveryStorageClass(t *testing.T) {
	kits := map[string]string{}
	kits["new"], _ = connected(t, awsOptions(t.TempDir(), startStandIn(t))).download(t, "")
	samples, err := filepath.Glob("testdata/recovery-kit-*.txt")
	if err != nil || len(samples) == 0 {
		t.Fatalf("no sample kits: %v", err)
	}
	for _, path := range samples {
		text, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		kits[filepath.Base(path)] = string(text)
	}
	for name, kit := range kits {
		t.Run(name, func(t *testing.T) { followKit(t, kit) })
	}
}

func followKit(t *testing.T, kit string) {
	endpoint := os.Getenv("AWS_ENDPOINT_URL")
	post := func(path, body string) {
		res, err := http.Post(endpoint+path, "application/json", strings.NewReader(body))
		if err != nil || res.StatusCode >= 300 {
			t.Fatalf("%s: %v %v", path, res, err)
		}
		res.Body.Close()
	}
	post("/moto-api/reset", "")
	// Each thaw takes until its status has been read twice.
	post("/moto-api/state-manager/set-transition", `{"model_name": "s3::keyrestore", "transition": {"progression": "manual", "times": 2}}`)

	var block struct {
		Region       string
		Repositories []struct{ Class, Hot, Cold string }
	}
	if err := json.Unmarshal([]byte(kitBlocks(kit, "settings-block")), &block); err != nil {
		t.Fatal(err)
	}
	if len(block.Repositories) != 3 {
		t.Fatalf("the kit covers %d storage classes, want 3", len(block.Repositories))
	}
	repositoryPassword := strings.TrimSpace(kitBlocks(kit, "repository-password"))

	// Nothing from the user's environment reaches the commands, and the test server is the only AWS.
	tools := t.TempDir()
	if err := os.Symlink(rusticPath, filepath.Join(tools, "rustic")); err != nil {
		t.Fatal(err)
	}
	run := func(dir, stdin, script string, env ...string) string {
		t.Helper()
		cmd := exec.Command("bash", "-ec", script)
		cmd.Dir, cmd.Stdin = dir, strings.NewReader(stdin)
		cmd.Env = append([]string{
			"HOME=" + dir, "PATH=" + tools + ":" + os.Getenv("PATH"), "AWS_ENDPOINT_URL=" + endpoint, "AWS_CONFIG_FILE=/dev/null",
			"AWS_SHARED_CREDENTIALS_FILE=/dev/null", "AWS_PAGER=", "THAW_POLL_SECONDS=1",
		}, env...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v\n%s\n%s", err, script, out)
		}
		return string(out)
	}
	admin := []string{"AWS_ACCESS_KEY_ID=admin", "AWS_SECRET_ACCESS_KEY=admin", "AWS_REGION=" + block.Region}
	aws := func(script string) string { t.Helper(); return run(t.TempDir(), "", script, admin...) }
	keysOf := func(user string) string {
		return strings.TrimSpace(aws("aws iam list-access-keys --user-name " + user + " --query 'AccessKeyMetadata[].AccessKeyId' --output text"))
	}
	createKey := func(command string) (id, secret string) {
		t.Helper()
		var out struct {
			AccessKey struct{ AccessKeyID, SecretAccessKey string }
		}
		if err := json.Unmarshal([]byte(aws(command)), &out); err != nil || out.AccessKey.AccessKeyID == "" {
			t.Fatalf("%s: %v", command, err)
		}
		return out.AccessKey.AccessKeyID, out.AccessKey.SecretAccessKey
	}
	// split separates the lines with this command from the others.
	split := func(script, command string) (with, without string) {
		for line := range strings.Lines(script) {
			if strings.Contains(line, command) {
				with += line
			} else {
				without += line
			}
		}
		if with == "" {
			t.Fatalf("the kit doesn't have the command %s", command)
		}
		return with, without
	}
	// Stands in for Terraform.
	aws("aws iam create-user --user-name rusticle-backup; aws iam create-user --user-name rusticle-restore")
	for _, r := range block.Repositories {
		for _, bucket := range []string{r.Hot, r.Cold} {
			aws("aws s3api create-bucket --bucket " + bucket + " --create-bucket-configuration LocationConstraint=" + block.Region)
		}
	}

	oldID, _ := createKey("aws iam create-access-key --user-name rusticle-backup")
	create, deleteOld := split(kitBlocks(kit, "sh backup key"), "create-access-key")
	aws(strings.ReplaceAll(deleteOld, "<access key ID>", oldID))
	newID, _ := createKey(create)
	if got := keysOf("rusticle-backup"); got != newID {
		t.Errorf("backup keys after replacing the old one = %q, want only %q", got, newID)
	}

	for _, r := range block.Repositories {
		t.Run(r.Class, func(t *testing.T) {
			source := awkwardFiles(t)
			want := describe(t, source)
			// What Rusticle will do: small packs, so that there are several to thaw.
			profile := t.TempDir()
			toml := fmt.Sprintf("[repository]\nrepository = \"opendal:s3\"\nrepo-hot = \"opendal:s3\"\n[repository.options]\nregion = %q\nroot = \"/\"\n"+
				"[repository.options-hot]\nbucket = %q\n[repository.options-cold]\nbucket = %q\ndefault_storage_class = %q\nchecksum_algorithm = \"crc32c\"\n",
				block.Region, r.Hot, r.Cold, r.Class)
			if err := os.WriteFile(filepath.Join(profile, "rustic.toml"), []byte(toml), 0o600); err != nil {
				t.Fatal(err)
			}
			backup := append([]string{"RUSTIC_PASSWORD=" + repositoryPassword, "RUSTIC_NO_CACHE=true"}, admin...)
			run(profile, "", "rustic init --set-datapack-size 1MiB", backup...)
			run(profile, "", "rustic backup --as-path /source '"+source+"'", backup...)
			snapshots := run(profile, "", "rustic snapshots --json 2>/dev/null", backup...)
			snapshot := regexp.MustCompile(`"id": *"([0-9a-f]{64})"`).FindStringSubmatch(snapshots)
			if snapshot == nil {
				t.Fatalf("no snapshot in %s", snapshots)
			}

			create, remove := split(kitBlocks(kit, "sh admin"), "create-access-key")
			id, secret := createKey(create)
			kinds := []string{"sh", "sh kit", "sh " + r.Class}
			if r.Class != "GLACIER_IR" { // the kit says to skip the thaw
				kinds = append(kinds, "sh archived")
			}
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "rusticle-recovery-kit.txt"), []byte(kit), 0o600); err != nil {
				t.Fatal(err)
			}
			steps := strings.ReplaceAll(kitBlocks(kit, kinds...), "<snapshot ID>", snapshot[1])
			out := run(dir, id+"\n"+secret+"\n"+repositoryPassword+"\n", steps)
			if !regexp.MustCompile(`(?m)^restore done`).MatchString(out) {
				t.Errorf("the restore didn't print \"restore done\":\n%s", out)
			}
			if thawed := regexp.MustCompile(`All \d+ packs are readable until`).MatchString(out); thawed != (r.Class != "GLACIER_IR") {
				t.Errorf("thawed = %v:\n%s", thawed, out)
			}
			if got := describe(t, filepath.Join(dir, "restored", "source")); !maps.Equal(got, want) {
				t.Errorf("restored files = %v\nwant %v", got, want)
			}
			aws(strings.ReplaceAll(remove, "<access key ID>", id))
			if got := keysOf("rusticle-restore"); got != "" && got != "None" {
				t.Errorf("restore keys left = %q", got)
			}
		})
	}
}

// awkwardFiles makes a folder with contents, names, permissions, dates and a link that a restore could get wrong.
func awkwardFiles(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	random := rand.NewChaCha8([32]byte{})
	for name, size := range map[string]int{
		"photos/large": 5_000_000, "photos/2": 1_500_000, "photos/3": 1_500_000, "empty": 0, "tiny": 1,
		"with space/it's \"quoted\" $HOME": 1000, "ünïcode/文件": 1000, "-dash": 1000, "private": 1000,
	} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		content := make([]byte, size)
		random.Read(content)
		if err := os.WriteFile(path, content, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, time.Time{}, time.Unix(1_000_000_000, 0)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(filepath.Join(dir, "private"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("photos/large", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	return dir
}

// describe gives the mode, and the date and hash or the target, of everything in a folder.
func describe(t *testing.T, dir string) map[string]string {
	t.Helper()
	found := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || path == dir {
			return err
		}
		name, _ := filepath.Rel(dir, path)
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			found[name] = info.Mode().String()
		case d.Type()&fs.ModeSymlink != 0:
			found[name], err = os.Readlink(path)
		default:
			var content []byte
			content, err = os.ReadFile(path)
			found[name] = fmt.Sprintf("%v %v %x", info.Mode(), info.ModTime().UTC(), sha256.Sum256(content))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}
