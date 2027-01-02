package service

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

// copiedColumns are in the settings copy, each with another value than in the test's database.
var copiedColumns = map[string]string{
	"plans.label":          "'plan-other'",
	"plans.name":           "'Other'",
	"plans.folders":        `'["/source/other"]'`,
	"plans.exclusions":     `'["*.other"]'`,
	"plans.storage_class":  "'GLACIER'",
	"plans.schedule_day":   "5",
	"plans.schedule_time":  "'05:55'",
	"plans.enabled":        "0",
	"plans.run_late":       "1",
	"plans.stop_hours":     "33",
	"plan_containers.name": "'other'",
	"upload_limit.mbit":    "55",
	"docker.endpoint":      "'tcp://other:2375'",
}

// leftOut is not in the settings copy, and why. A table stands for all of its columns.
var leftOut = map[string]string{
	"plans.id":             "only this database uses it; the label is what snapshots carry",
	"plans.saved_at":       "what happened here, not a setting",
	"plans.scheduled_at":   "what happened here, not a setting",
	"plan_containers.plan": "the copy has the names in their plan",
	"upload_limit.id":      "always 1",
	"docker.id":            "always 1",
	"admin":                "the admin password",
	"secrets":              "the repository password, the backup key and the webhook's address",
	"connection":           "recovery needs the settings block to find the copy, so the recovery kit has it",
	"limits":               "read from AWS",
	"limit_values":         "read from AWS",
	"recovery_kit":         "about this install's setup",
	"runs":                 "run history. TestAnUnconfirmedDropIsInTheCopy covers the one thing that plans need from it",
	"unread_files":         "run history",
	"stopped_containers":   "run history",
	"queue":                "what happens here now",
	"alert_deliveries":     "about alerts that were sent",
	"told":                 "about alerts that were sent",
	"settings_copy":        "about the copy itself",
}

// If this fails for a new column: add it to copiedSettings and copiedColumns if recovery needs it to go on, and
// otherwise to leftOut. A table of its own also needs a row in settingsDatabase. After a release, a new field also
// needs a new copyFormat.
func TestEverySettingIsInTheCopyOrLeftOutOnPurpose(t *testing.T) {
	t.Parallel()
	db := settingsDatabase(t)
	rows, err := db.Query("SELECT t.name, c.name FROM sqlite_schema AS t JOIN pragma_table_info(t.name) AS c WHERE t.type = 'table' ORDER BY 1, 2")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var found []string
	for rows.Next() {
		var table, column string
		if err := rows.Scan(&table, &column); err != nil {
			t.Fatal(err)
		}
		name := table + "." + column
		found = append(found, table, name)
		_, copied := copiedColumns[name]
		if (leftOut[table] != "" || leftOut[name] != "") == copied {
			t.Errorf("%s has to be in the settings copy or left out on purpose, and not both", name)
		}
	}
	for name := range copiedColumns {
		if !slices.Contains(found, name) {
			t.Errorf("%s does not exist", name)
		}
	}
	for name := range leftOut {
		if !slices.Contains(found, name) {
			t.Errorf("%s does not exist", name)
		}
	}
}

func TestEachCopiedColumnChangesTheCopy(t *testing.T) {
	t.Parallel()
	for name, value := range copiedColumns {
		db := settingsDatabase(t)
		before := copied(t, db)
		table, column, _ := strings.Cut(name, ".")
		if _, err := db.Exec("UPDATE " + table + " SET " + column + " = " + value); err != nil {
			t.Fatal(err)
		}
		if after := copied(t, db); after == before || !strings.Contains(after, strings.Trim(value, "'")) && value != "0" && value != "1" {
			t.Errorf("%s is not in the copy: %s", name, after)
		}
	}
}

func TestAnUnconfirmedDropIsInTheCopy(t *testing.T) {
	t.Parallel()
	db := settingsDatabase(t)
	run := func(snapshot string, dropped int) {
		if _, err := db.Exec(`INSERT INTO runs (plan, name, folders, exclusions, storage_class, started_at, ended_at, result, snapshot, dropped)
			VALUES (1, 'Photos', '[]', '[]', 'DEEP_ARCHIVE', 1, 2, 'succeeded', ?, ?)`, snapshot, dropped); err != nil {
			t.Fatal(err)
		}
	}
	const none = `"unconfirmedDrop":null`
	run("full", 0)
	if got := copied(t, db); !strings.Contains(got, none) {
		t.Errorf("after a good backup = %s", got)
	}
	run("first", 1)
	run("second", 1)
	if got := copied(t, db); !strings.Contains(got, `"unconfirmedDrop":{"snapshot":"second","reference":"full"}`) {
		t.Errorf("after two drops = %s", got)
	}
	if _, err := db.Exec("UPDATE runs SET drop_confirmed_at = 3 WHERE snapshot = 'second'"); err != nil {
		t.Fatal(err)
	}
	if got := copied(t, db); !strings.Contains(got, none) {
		t.Errorf("after confirming = %s", got)
	}
}

// settingsDatabase has a row in every table with copied columns.
func settingsDatabase(t *testing.T) *store {
	t.Helper()
	db, err := openStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(`INSERT INTO plans (id, label, name, folders, exclusions, storage_class, schedule_day, schedule_time)
		VALUES (1, 'plan-x', 'Photos', '["/source/photos"]', '["*.tmp"]', 'DEEP_ARCHIVE', 3, '04:30'); INSERT INTO upload_limit VALUES (1, 40);
		INSERT INTO docker VALUES (1, 'tcp://socket-proxy:2375'); INSERT INTO plan_containers VALUES (1, 'database')`); err != nil {
		t.Fatal(err)
	}
	return db
}

func copied(t *testing.T, db *store) string {
	t.Helper()
	c, err := db.copiedSettings(time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	text, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}
