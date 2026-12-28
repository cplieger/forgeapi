package forgeapi

import (
	"testing"
	"time"
)

// The page read for the last ten of n rows holds them all, and still ends past
// the last row after five more were written.
func TestTheLastPageHoldsTheLastTenAndRoomForMore(t *testing.T) {
	for n := 1; n <= 5000; n++ {
		page, size := lastPage(n, 100)
		first, last := (page-1)*size+1, page*size
		if size < 1 || size > 100 || first > max(1, n-9) || last < n+5 {
			t.Fatalf("lastPage(%d, 100) = page %d of %d, rows %d to %d, want the last ten and room for five", n, page, size, first, last)
		}
	}
}

func TestChangesAtHeadIsUnknownWhereNoCommitTells(t *testing.T) {
	for name, test := range map[string]struct {
		commits []string
		head    string
		want    Support
	}{
		"nobody asks":                       {nil, "b", SupportNo},
		"for the head":                      {[]string{"a", "b"}, "b", SupportYes},
		"for another":                       {[]string{"a"}, "b", SupportNo},
		"one names no commit":               {[]string{"a", ""}, "b", SupportUnknown},
		"one names none, one the head":      {[]string{"", "b"}, "b", SupportYes},
		"the head is unknown":               {[]string{"a"}, "", SupportUnknown},
		"neither head nor commit is stated": {[]string{""}, "", SupportUnknown},
	} {
		t.Run(name, func(t *testing.T) {
			if got := changesAtHead(test.commits, test.head); got != test.want {
				t.Errorf("changesAtHead(%q, %q) = %v, want %v", test.commits, test.head, got, test.want)
			}
		})
	}
}

// Of two words of one second the one the forge lists later is the newer.
func TestTheNewestWordOfOneSecondIsTheLaterListed(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	got := newest([]Word{{At: at.Add(-time.Hour), Author: "first"}, {At: at, Author: "person"}, {At: at, Author: "bot"}})
	if len(got) != 3 || got[0].Author != "bot" || got[1].Author != "person" || got[2].Author != "first" {
		t.Errorf("newest = %+v, want bot, person, first", got)
	}
}
