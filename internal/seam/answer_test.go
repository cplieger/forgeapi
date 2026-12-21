package seam_test

import (
	"errors"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// An extension that reads a page on an Answer no exchange returned gets a
// request_invalid refusal, never a panic.
func TestAPageReadOnTheZeroAnswerIsRefused(t *testing.T) {
	var a seam.Answer
	if _, err := a.StatesNext(1); !isInvalid(err) {
		t.Errorf("Answer{}.StatesNext(1) = %v, want %s", err, forgeapi.CodeRequestInvalid)
	}
	more := true
	if _, err := a.Next(seam.PageInfo{HasNextPage: &more}); !isInvalid(err) {
		t.Errorf("Answer{}.Next = %v, want %s", err, forgeapi.CodeRequestInvalid)
	}
}

func isInvalid(err error) bool {
	var fe *forgeapi.Error
	return errors.As(err, &fe) && fe.Code == forgeapi.CodeRequestInvalid
}
