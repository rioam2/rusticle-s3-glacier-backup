package service

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// settingsBlock is what Terraform prints. See terraform/settings.tf.
type settingsBlock struct {
	Version        *int         `json:"version"`
	Region         string       `json:"region"`
	Repositories   []repository `json:"repositories"`
	SettingsBucket string       `json:"settings_bucket"`
	UserNames      userNames    `json:"user_names"`
}

// userNames are the AWS users that hold the backup and restore keys.
type userNames struct {
	Backup  string `json:"backup"`
	Restore string `json:"restore"`
}

type repository struct {
	Class string `json:"class"`
	Hot   string `json:"hot"`
	Cold  string `json:"cold"`
}

const settingsBlockVersion = 1

var (
	regionName = regexp.MustCompile(`^[a-z]{2}(-[a-z]+)+-[0-9]+$`)
	bucketName = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)
	userName   = regexp.MustCompile(`^[\w+=,.@-]{1,64}$`) // what AWS allows, which is also safe in a command
	classNames = map[string]string{
		"GLACIER_IR": "Instant Retrieval", "GLACIER": "Flexible Retrieval", "DEEP_ARCHIVE": "Deep Archive",
	}
)

// parseSettingsBlock also returns the block's own JSON, which is what gets stored, so fields
// that this version doesn't know are kept. Errors are full sentences for the user.
func parseSettingsBlock(text string) (block settingsBlock, plain string, err error) {
	plain = strings.TrimSpace(text)
	if plain == "" {
		return block, "", errors.New("Paste the settings block that Terraform printed.")
	}
	// "terraform apply" prints it as a quoted string after its name; "terraform output -raw" as plain JSON.
	if name, value, ok := strings.Cut(plain, "="); ok && strings.TrimSpace(name) == "settings_block" {
		plain = strings.TrimSpace(value)
	}
	if strings.HasPrefix(plain, `"`) {
		json.Unmarshal([]byte(plain), &plain) // if this fails, so does the next one
	}
	if json.Unmarshal([]byte(plain), &block) != nil {
		return block, "", errors.New("This is not a settings block, or part of it is missing. Copy all of what \"terraform output -raw settings_block\" prints, from the first brace to the last.")
	}
	if block.Version == nil {
		return block, "", errors.New("This settings block has no version, so it is incomplete or something else. Copy all of what \"terraform output -raw settings_block\" prints.")
	}
	if *block.Version != settingsBlockVersion {
		return block, "", fmt.Errorf("This settings block is version %d. This Rusticle understands version %d. Update Rusticle, or print a new block with the matching Terraform module.", *block.Version, settingsBlockVersion)
	}
	// The names Terraform uses unless others are chosen, for a block without any.
	block.UserNames.Backup = cmp.Or(block.UserNames.Backup, "rusticle-backup")
	block.UserNames.Restore = cmp.Or(block.UserNames.Restore, "rusticle-restore")
	if problem := block.problem(); problem != "" {
		return block, "", fmt.Errorf("This settings block %s. Print it again with \"terraform output -raw settings_block\" and copy all of it.", problem)
	}
	return block, plain, nil
}

// buckets lists the hot, cold and settings buckets.
func (b settingsBlock) buckets() (names []string) {
	for _, r := range b.Repositories {
		names = append(names, r.Hot, r.Cold)
	}
	return append(names, b.SettingsBucket)
}

func (b settingsBlock) problem() string {
	if !regionName.MatchString(b.Region) {
		return "names no valid region"
	}
	if !userName.MatchString(b.UserNames.Backup) || !userName.MatchString(b.UserNames.Restore) {
		return "has no valid user names"
	}
	if len(b.Repositories) == 0 {
		return "lists no repositories"
	}
	classes, buckets := map[string]bool{}, map[string]bool{}
	bucket := func(what, name string) string {
		if !bucketName.MatchString(name) {
			return "has no valid name for the " + what
		}
		if buckets[name] {
			return fmt.Sprintf("uses the bucket %s more than once", name)
		}
		buckets[name] = true
		return ""
	}
	for _, r := range b.Repositories {
		if classNames[r.Class] == "" {
			return fmt.Sprintf("has a repository with the unknown storage class %q", r.Class)
		}
		if classes[r.Class] {
			return fmt.Sprintf("lists the storage class %s more than once", r.Class)
		}
		classes[r.Class] = true
		for what, name := range map[string]string{"hot": r.Hot, "cold": r.Cold} {
			if problem := bucket(what+" bucket of "+r.Class, name); problem != "" {
				return problem
			}
		}
	}
	return bucket("settings bucket", b.SettingsBucket)
}
