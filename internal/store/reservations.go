package store

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"

	"github.com/Sunnyshinnny776/cross-ping/internal/paths"
)

// Reservation is a reservation record, reservations/<id>.json.
type Reservation struct {
	ID             string   `json:"id"`
	Session        string   `json:"session"`
	Root           string   `json:"root"`
	Pattern        string   `json:"pattern"`
	Reason         string   `json:"reason"`
	CreatedAt      int64    `json:"createdAt"`
	ExpiresAt      int64    `json:"expiresAt"`
	AcknowledgedBy []string `json:"acknowledgedBy"`
}

const reservationsDir = "reservations"

// ReservationsLock is the lock under which reservations are created, renewed, acknowledged,
// released and deleted.
const ReservationsLock = "reservations"

var reservationIDPattern = regexp.MustCompile(`^r[0-9a-f]{16}$`)

// ReservationID is "r" + the first 16 hex digits of SHA-1 of session NUL root NUL pattern.
func ReservationID(session, root, pattern string) string {
	return "r" + sha1Hex(session + "\x00" + root + "\x00" + pattern)[:16]
}

func reservationFile(id string) (string, error) {
	if !reservationIDPattern.MatchString(id) {
		return "", fmt.Errorf("invalid reservation id %q", id)
	}
	dir, err := subdir(reservationsDir)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, id+".json"), nil
}

func reservationsPath() string {
	root, err := paths.StateDir()
	if err != nil {
		return ""
	}
	return filepath.Join(root, reservationsDir)
}

// HasReservations reports whether any reservation file exists; it probes no process.
func HasReservations() bool {
	dir := reservationsPath()
	return dir != "" && len(listJSON(dir)) > 0
}

// ListReservations reads every reservation without a lock, sorted by createdAt, then ID; records
// that cannot be read are skipped.
func ListReservations() []Reservation {
	dir := reservationsPath()
	if dir == "" {
		return nil
	}
	var list []Reservation
	for _, name := range listJSON(dir) {
		var r Reservation
		if ReadJSON(filepath.Join(dir, name), &r) && r.ID+".json" == name {
			list = append(list, r)
		}
	}
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].CreatedAt != list[j].CreatedAt {
			return list[i].CreatedAt < list[j].CreatedAt
		}
		return list[i].ID < list[j].ID
	})
	return list
}

// ReadReservation reads one reservation.
func ReadReservation(id string) (Reservation, bool) {
	path, err := reservationFile(id)
	if err != nil {
		return Reservation{}, false
	}
	var r Reservation
	return r, ReadJSON(path, &r) && r.ID == id
}

// WriteReservation writes r; the caller holds ReservationsLock.
func WriteReservation(r Reservation) error {
	path, err := reservationFile(r.ID)
	if err != nil {
		return err
	}
	if r.AcknowledgedBy == nil {
		r.AcknowledgedBy = []string{}
	}
	return WriteJSON(path, r)
}

// DeleteReservation deletes one reservation; a missing file is not an error. The caller holds
// ReservationsLock.
func DeleteReservation(id string) error {
	path, err := reservationFile(id)
	if err != nil {
		return err
	}
	return removeFile(path)
}

// ReleaseReservations deletes every reservation of session id, in every root.
func ReleaseReservations(id string) error {
	if !ValidSessionID(id) || !HasReservations() {
		return nil
	}
	return WithLock(ReservationsLock, func() error {
		var errs []error
		for _, r := range ListReservations() {
			if r.Session == id {
				errs = append(errs, DeleteReservation(r.ID))
			}
		}
		return errors.Join(errs...)
	})
}
