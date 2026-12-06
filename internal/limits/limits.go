// Package limits reads each product's rate-limit figures.
package limits

import "time"

// ResetAt is the instant sec Unix seconds names, in UTC, and the zero time for
// 0, so a reset carries no zone name an answer chose.
func ResetAt(sec int64) time.Time {
	if sec == 0 {
		return time.Time{}
	}
	return time.Unix(sec, 0).UTC()
}
