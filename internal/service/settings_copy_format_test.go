package service

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// samplePassword opens the samples in testdata. It protects nothing else.
const samplePassword = "SAMPLEPASSWORDSAMPLEPASSWO"

// sampleCopy uses everything that the format has.
var sampleCopy = settingsCopy{
	Save:    "SAMPLESAVE",
	SavedAt: time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC),
	Settings: copiedSettings{
		Host: "rusticle", TimeZone: "Europe/Berlin", UploadLimit: new(int64(40)), Docker: "tcp://socket-proxy:2375",
		Plans: []copiedPlan{
			{Label: "plan-ONE", planSettings: planSettings{
				runSettings: runSettings{Name: "Photos", Folders: list{"/source/photos", "/source/scans"}, Exclusions: list{"*.tmp"}, StorageClass: "DEEP_ARCHIVE"},
				Schedule:    schedule{Day: new(3), Time: "04:30"}, Enabled: true, Containers: list{"app", "database"}, RunLate: true, StopHours: 5,
			}, Drop: &copiedDrop{Snapshot: "abc", Reference: "def"}},
			{Label: "plan-TWO", planSettings: planSettings{
				runSettings: runSettings{Name: "Documents", Folders: list{"/source/documents"}, Exclusions: list{}, StorageClass: "GLACIER_IR"},
				Schedule:    nightly, Containers: list{}, StopHours: 2,
			}},
		},
	},
}

// Samples of released formats stay as they are, because a copy may be years old when it is needed. A new format
// needs a new sample: seal sampleCopy with samplePassword.
func TestEveryFormatOfTheSettingsCopyCanBeRead(t *testing.T) {
	t.Parallel()
	for format := 1; format <= copyFormat; format++ {
		data, err := os.ReadFile(filepath.Join("testdata", fmt.Sprintf("settings-copy-%d", format)))
		if err != nil {
			t.Fatal(err)
		}
		if got, err := openCopy(data, samplePassword); err != nil || !reflect.DeepEqual(got, sampleCopy) {
			t.Errorf("format %d = %+v, %v", format, got, err)
		}
	}
}

func TestASettingsCopyOpensOnlyUnchangedAndWithItsPassword(t *testing.T) {
	t.Parallel()
	data, err := sealCopy(sampleCopy, samplePassword)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := openCopy(data, samplePassword); err != nil || !reflect.DeepEqual(got, sampleCopy) {
		t.Fatalf("copy = %+v, %v", got, err)
	}
	if _, err := openCopy(data, "another password"); err != errCopyPassword {
		t.Errorf("another password: %v", err)
	}
	// Each bit of the header matters too, which holds the version.
	for n := range data {
		changed := bytes.Clone(data)
		changed[n] ^= 1
		if _, err := openCopy(changed, samplePassword); err == nil {
			t.Fatalf("a copy with byte %d changed was opened", n)
		}
	}
	changed := bytes.Clone(data)
	changed[len(data)-1] ^= 1
	header, sealed, _ := bytes.Cut(data, []byte("\n"))
	for name, damaged := range map[string][]byte{
		"last byte changed": changed, "cut off": data[:len(data)-1], "header only": header, "nothing sealed": data[:len(header)+1], "empty": nil, "something else": []byte("config"),
		"no version":         append([]byte("{}\n"), sealed...),
		"header spaced out":  append(append(bytes.Clone(header), " \n"...), sealed...),
		"another header key": append([]byte(strings.Replace(string(header), "{", `{"x":1,`, 1)+"\n"), sealed...),
	} {
		if _, err := openCopy(damaged, samplePassword); err != errCopyDamaged {
			t.Errorf("%s: %v, want damaged", name, err)
		}
	}
}

func TestNoTwoSavesShareAKeyAndNothingInThemIsReadable(t *testing.T) {
	t.Parallel()
	a, _ := sealCopy(sampleCopy, samplePassword)
	b, _ := sealCopy(sampleCopy, samplePassword)
	headerA, _, _ := bytes.Cut(a, []byte("\n"))
	headerB, _, _ := bytes.Cut(b, []byte("\n"))
	if bytes.Equal(headerA, headerB) {
		t.Error("two saves have the same salt")
	}
	for _, text := range []string{"Photos", "/source", "SAMPLESAVE", "DEEP_ARCHIVE", samplePassword} {
		if bytes.Contains(a, []byte(text)) {
			t.Errorf("the copy shows %q", text)
		}
	}
}

func TestNewerSettingsCopiesAreRefusedWithTheVersionNeeded(t *testing.T) {
	t.Parallel()
	for header, want := range map[string]string{
		`{"version":2,"needs":"1.4.0","key":"something new"}`: "Rusticle 1.4.0 or later",
		`{"version":2}`: "a newer version of Rusticle",
		// Nobody can vouch for this text, because this version can't check it.
		`{"version":2,"needs":"1.4 <script>"}`: "a newer version of Rusticle",
	} {
		_, err := openCopy([]byte(header+"\nsealed in a new way"), samplePassword)
		var newer newerCopy
		if !errors.As(err, &newer) || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "format 2") || strings.Contains(err.Error(), "script") {
			t.Errorf("%s: %v, want %q", header, err, want)
		}
	}
	// A field that this version doesn't know must not get lost without a word.
	data, err := sealText([]byte(`{"save":"x","savedAt":"2030-01-02T03:04:05Z","settings":{"new":1}}`), samplePassword)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := openCopy(data, samplePassword); !errors.As(err, new(newerCopy)) {
		t.Errorf("unknown field: %v", err)
	}
}
