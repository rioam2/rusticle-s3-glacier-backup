package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

// This file notices files that went missing, for example because a disk is not mounted: folders that are missing
// or empty before a backup, and a large drop in files after it.

// folderWait gives a sleeping disk time to start. A dead network share may never answer.
const folderWait = time.Minute

// largeDropPercent is how much of a plan's files, or of their total size, has to be gone for a warning. README.md
// explains the choice.
const largeDropPercent = 10

var errNoAnswer = errors.New("no answer")

// within gives up on f after a while, or when ctx ends. Nothing can stop f itself while it waits for a dead mount.
func within(ctx context.Context, wait time.Duration, f func() error) error {
	done := make(chan error, 1)
	go func() { done <- f() }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(wait):
		return errNoAnswer
	}
}

// checkFolders looks at the folders of a plan before a backup, and names those that are empty.
func (s *Service) checkFolders(ctx context.Context, folders []string) (empty []string, problem *attentionItem, err error) {
	for _, folder := range folders {
		var isEmpty bool
		err := within(ctx, folderWait, func() (err error) {
			if err = s.checkFolder(folder); err == nil {
				isEmpty = hasNothing(folder)
			}
			return err
		})
		switch {
		case ctx.Err() != nil:
			return nil, nil, ctx.Err()
		case err == errMissing:
			return nil, &attentionItem{"Nothing was backed up: a folder is missing",
				fmt.Sprintf("The folder %s was not found, so nothing was copied. %s Mount the folder, then run the plan again.", folder, storedSafe)}, nil
		case err == errNoAnswer:
			return nil, &attentionItem{"Nothing was backed up: a folder doesn't answer",
				fmt.Sprintf("The folder %s could not be opened within a minute, so nothing was copied. %s Check the disk or network share that it is on, then run the plan again.", folder, storedSafe)}, nil
		case err != nil:
			return nil, &attentionItem{"Nothing was backed up: a folder can't be used",
				fmt.Sprintf("%v %s Correct the folder or edit the plan, then run it again.", err, storedSafe)}, nil
		case isEmpty:
			empty = append(empty, folder)
		}
	}
	return empty, nil, nil
}

// hasNothing reads only the first name. A folder that can't be read is left to rustic, which reports it.
func hasNothing(folder string) bool {
	f, err := os.Open(folder)
	if err != nil {
		return false
	}
	defer f.Close()
	_, err = f.Readdirnames(1)
	return err == io.EOF
}

// checkEmptied says what is wrong if the plan's previous snapshot has files in folders that are empty now.
func (s *Service) checkEmptied(ctx context.Context, plan int64, empty []string) (*backupResult, error) {
	snapshot, class, err := s.db.lastSnapshot(plan)
	if err != nil || snapshot == "" {
		return nil, err
	}
	repo, err := s.repository(class)
	if err != nil {
		return nil, err
	}
	var emptied []string
	for _, folder := range empty {
		had, err := s.rustic.hadFiles(ctx, repo, snapshot, folder)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			s.log.Printf("look for %s in snapshot %s: %v", folder, snapshot, err)
			return &backupResult{foundEmpty: true, problem: &attentionItem{"Nothing was backed up: a folder is empty",
				fmt.Sprintf("The folder %s is empty, and Rusticle could not read whether the previous snapshot has files in it, so nothing was copied. %s The container log says why. %s", folder, storedSafe, emptiedAdvice)}}, nil
		}
		if had {
			emptied = append(emptied, folder)
		}
	}
	if emptied == nil {
		return nil, nil
	}
	what := "The folder " + emptied[0] + " is empty"
	if len(emptied) > 1 {
		what = "The folders " + strings.Join(emptied, ", ") + " are empty"
	}
	return &backupResult{foundEmpty: true, final: true, problem: &attentionItem{"Nothing was backed up: a folder is empty",
		what + ", but the previous snapshot has files there, so nothing was copied. " + storedSafe + " " + emptiedAdvice}}, nil
}

const emptiedAdvice = "Check that its disk or share is mounted, then run the plan again. If it is meant to be empty, open the run in Rusticle and choose “Back up anyway”."

// lastSnapshot is the plan's previous snapshot, or empty without one.
func (s *store) lastSnapshot(plan int64) (snapshot, class string, err error) {
	err = s.QueryRow("SELECT snapshot, storage_class FROM runs WHERE plan = ? AND snapshot IS NOT NULL ORDER BY id DESC LIMIT 1", plan).Scan(&snapshot, &class)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return snapshot, class, err
}

// contents is how much a snapshot holds.
type contents struct {
	files int64
	size  *int64 // bytes, nil if unknown
}

func (c contents) String() string {
	text := fmt.Sprintf("%d files", c.files)
	if c.files == 1 {
		text = "1 file"
	}
	if c.size == nil {
		return text
	}
	size, units := float64(*c.size), []string{"B", "KB", "MB", "GB", "TB"}
	for size >= 1000 && len(units) > 1 {
		size, units = size/1000, units[1:]
	}
	return fmt.Sprintf("%s (%.4g %s)", text, size, units[0])
}

// largeDrop says whether largeDropPercent or more of the files, or of their size, is gone.
func largeDrop(before, after contents) bool {
	gone := func(before, after int64) bool { return before > 0 && (before-after)*100 >= before*largeDropPercent }
	return gone(before.files, after.files) || before.size != nil && after.size != nil && gone(*before.size, *after.size)
}

// passed is the condition for runs whose snapshot later ones can be compared with.
const passed = "snapshot IS NOT NULL AND (dropped = 0 OR drop_confirmed_at IS NOT NULL)"

// checkDrop compares a new snapshot with the plan's last one that passed, unless the plan's folders or exclusions
// changed since. Then the new one passes.
func checkDrop(tx *sql.Tx, r *run, b *backupResult) error {
	var before contents
	var old runSettings
	var at int64
	err := tx.QueryRow("SELECT files, size, folders, exclusions, ended_at FROM runs WHERE plan = ? AND "+passed+" ORDER BY id DESC LIMIT 1", r.Plan).
		Scan(&before.files, &before.size, &old.Folders, &old.Exclusions, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	now := contents{b.files, &b.size}
	if !sameItems(old.Folders, r.Settings.Folders) || !sameItems(old.Exclusions, r.Settings.Exclusions) || !largeDrop(before, now) {
		return nil
	}
	text := fmt.Sprintf("The new snapshot has %v. The one from %s has %v. %s Until this is settled, retention removes none of the plan's snapshots. "+
		"Check that every disk and share of the plan is mounted, then run the plan again. If the files are gone on purpose, open the run in Rusticle and confirm the drop.",
		now, utc(time.Unix(at, 0)), before, storedSafe)
	if b.problem != nil {
		text += " Also: " + b.problem.Title + "."
	}
	r.Result, r.Dropped, b.problem = "succeededWithWarnings", true, &attentionItem{"Large drop in files", text}
	return nil
}

// sameItems compares two lists whose order means nothing.
func sameItems(a, b list) bool {
	return slices.Equal(slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b)))
}

// confirmDrop accepts that much less is in a snapshot, which must be the plan's newest one. Otherwise, a user who
// looks at an old page would accept a drop that they never saw.
func (s *Service) confirmDrop(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	done, err := s.db.Exec(`UPDATE runs SET drop_confirmed_at = coalesce(drop_confirmed_at, ?) WHERE id = ? AND dropped = 1
		AND id = (SELECT max(id) FROM runs AS newest WHERE newest.plan = runs.plan AND snapshot IS NOT NULL)`, s.now().Unix(), id)
	var changed int64
	if err == nil {
		changed, err = done.RowsAffected()
	}
	var found []run
	if err == nil && changed == 0 {
		found, err = s.db.runs("id = ?", id)
	}
	switch {
	case err != nil:
		s.fail(w, err)
	case changed == 1:
		s.wakeSettings()
		w.WriteHeader(http.StatusNoContent)
	case len(found) == 0:
		refuse(w, http.StatusNotFound, noRun)
	case !found[0].Dropped:
		refuse(w, http.StatusConflict, "this backup has no large drop in files")
	default:
		refuse(w, http.StatusConflict, "a newer backup was made in the meantime, so look at that one")
	}
}
