package service

import (
	"database/sql"
	"errors"
	"net/http"
)

// maxUploadLimit is in megabits per second. rustic holds its limit in 32 bits, as bytes.
const maxUploadLimit = 10000

type uploadLimit struct {
	Mbit *int64 `json:"mbit"` // null if uploads are not limited
}

func (s *Service) uploadLimit(w http.ResponseWriter, r *http.Request) {
	mbit, err := s.db.uploadLimit()
	if err != nil {
		s.fail(w, err)
		return
	}
	limit := uploadLimit{}
	if mbit > 0 {
		limit.Mbit = &mbit
	}
	writeJSON(w, http.StatusOK, limit)
}

// setUploadLimit applies from the next run, because rustic reads its limit only once.
func (s *Service) setUploadLimit(w http.ResponseWriter, r *http.Request) {
	var limit uploadLimit
	if !readJSON(w, r, &limit) {
		return
	}
	if limit.Mbit != nil && (*limit.Mbit < 1 || *limit.Mbit > maxUploadLimit) {
		refuse(w, http.StatusBadRequest, "the limit has to be a whole number of Mbit/s from 1 to 10000")
		return
	}
	query := "INSERT OR REPLACE INTO upload_limit (id, mbit) VALUES (1, ?)"
	if limit.Mbit == nil {
		query = "DELETE FROM upload_limit WHERE ? IS NULL"
	}
	if _, err := s.db.Exec(query, limit.Mbit); err != nil {
		s.fail(w, err)
		return
	}
	s.wakeSettings()
	w.WriteHeader(http.StatusNoContent)
}

// uploadLimit is 0 if uploads are not limited.
func (s *store) uploadLimit() (mbit int64, err error) {
	err = s.QueryRow("SELECT mbit FROM upload_limit").Scan(&mbit)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return mbit, err
}
