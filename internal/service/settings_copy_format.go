package service

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// This file defines the settings copy: a line of JSON that says how to open it, then the sealed settings.

const (
	// copyFormat changes when an older Rusticle can't read a copy, or would lose something by reading it. From the
	// second format on, the header also has to say which Rusticle it needs. Keep a sample of every format in testdata.
	copyFormat = 1

	copySaltSize = 32
	copyKeySize  = 32 // AES-256
)

// settingsCopy is what is sealed. It must never hold a password, a key, a webhook's address or run history.
type settingsCopy struct {
	Save     string         `json:"save"` // the ID of the save
	SavedAt  time.Time      `json:"savedAt"`
	Settings copiedSettings `json:"settings"`
}

// copiedSettings is everything that recovery needs to go on. TestEverySettingIsInTheCopyOrLeftOutOnPurpose fails
// until a new column of the database is here or on its list.
type copiedSettings struct {
	Host        string       `json:"snapshotHost"`
	TimeZone    string       `json:"timeZone"`
	UploadLimit *int64       `json:"uploadLimitMbit"` // nil if uploads are not limited
	Docker      string       `json:"dockerEndpoint"`  // empty if Rusticle has no access to Docker
	Plans       []copiedPlan `json:"plans"`
}

type copiedPlan struct {
	Label string `json:"label"` // on every snapshot of the plan
	planSettings
	Drop *copiedDrop `json:"unconfirmedDrop"`
}

// copiedDrop is a large drop in files that nobody confirmed. Both snapshots say how much they hold.
type copiedDrop struct {
	Snapshot  string `json:"snapshot"`  // the latest one, with much less in it
	Reference string `json:"reference"` // the last one that passed
}

// copyHeader can be read without the password.
type copyHeader struct {
	Version int    `json:"version"`
	Needs   string `json:"needs,omitempty"` // the first Rusticle that reads this format, if the format isn't the first one
	Salt    []byte `json:"salt"`
	Check   []byte `json:"check"` // tells another password from damage
}

var (
	errCopyPassword = errors.New("it was made with another repository password")
	errCopyDamaged  = errors.New("it is damaged, or something else wrote it")
)

// newerCopy is the refusal of a format that this version doesn't know.
type newerCopy struct{ header copyHeader }

var releaseNumber = regexp.MustCompile(`^[0-9]{1,4}(\.[0-9]{1,4}){1,2}$`)

func (e newerCopy) Error() string {
	needs := "a newer version of Rusticle"
	if releaseNumber.MatchString(e.header.Needs) { // nothing vouches for this text
		needs = "Rusticle " + e.header.Needs + " or later"
	}
	return fmt.Sprintf("it has format %d and needs %s. This one reads formats up to %d", e.header.Version, needs, copyFormat)
}

// copyKeys derives the key of one save, and a value that shows whether the password is right. A slow hash would add
// nothing, because Rusticle makes the password from at least 128 random bits.
func copyKeys(password string, salt []byte) (aead cipher.AEAD, check []byte, err error) {
	keys, err := hkdf.Key(sha256.New, []byte(password), salt, "rusticle settings copy", 2*copyKeySize)
	if err != nil {
		return nil, nil, err
	}
	block, err := aes.NewCipher(keys[:copyKeySize])
	if err != nil {
		return nil, nil, err
	}
	aead, err = cipher.NewGCMWithRandomNonce(block)
	return aead, keys[copyKeySize:], err
}

func sealCopy(c settingsCopy, password string) ([]byte, error) {
	text, err := json.Marshal(c)
	if err != nil {
		return nil, err
	}
	return sealText(text, password)
}

// sealText uses a new salt and so a new key each time. No nonce can repeat under it.
func sealText(text []byte, password string) ([]byte, error) {
	salt := make([]byte, copySaltSize)
	rand.Read(salt)
	aead, check, err := copyKeys(password, salt)
	if err != nil {
		return nil, err
	}
	header, err := json.Marshal(copyHeader{Version: copyFormat, Salt: salt, Check: check})
	if err != nil {
		return nil, err
	}
	header = append(header, '\n')
	// The header is bound to the rest, so that nobody can change its version.
	return append(header, aead.Seal(nil, nil, text, header)...), nil
}

// openCopy returns errCopyPassword, errCopyDamaged or a newerCopy if it can't be used.
func openCopy(data []byte, password string) (c settingsCopy, err error) {
	line, sealed, _ := bytes.Cut(data, []byte("\n"))
	var header copyHeader
	if json.Unmarshal(line, &header) != nil || header.Version < 1 {
		return c, errCopyDamaged
	}
	if header.Version > copyFormat {
		return c, newerCopy{header}
	}
	aead, check, err := copyKeys(password, header.Salt)
	if err != nil {
		return c, err
	}
	if len(header.Salt) != copySaltSize || len(header.Check) != len(check) {
		return c, errCopyDamaged
	}
	if subtle.ConstantTimeCompare(check, header.Check) == 0 {
		return c, errCopyPassword
	}
	text, err := aead.Open(nil, nil, sealed, data[:min(len(line)+1, len(data))])
	if err != nil {
		return c, errCopyDamaged
	}
	in := json.NewDecoder(bytes.NewReader(text))
	in.DisallowUnknownFields()
	if err := in.Decode(&c); err != nil {
		if strings.Contains(err.Error(), "unknown field") {
			return settingsCopy{}, newerCopy{header}
		}
		return settingsCopy{}, errCopyDamaged
	}
	return c, nil
}
