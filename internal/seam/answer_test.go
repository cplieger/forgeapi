package seam_test

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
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

// A page refusal of a document's answer is recorded on the GraphQL arm the
// document went out over.
func TestADocumentPageRefusalIsRecordedOnTheGraphQLArm(t *testing.T) {
	f := githubFake(t, map[string]reply{docRoute: {body: `{"data":{"rateLimit":{"cost":1},"repository":{"databaseId":7,"nameWithOwner":"o/r","things":[]}}}`}})
	var log armLog
	conn := openDotComLogging(t, f, &log)
	a, err := conn.Document(t.Context(), seam.Lookup(pkgSeam, opDocList), &seam.Doc{Repo: docRef("o/r"), Vars: map[string]any{"first": 1}}, &json.RawMessage{})
	if err != nil {
		t.Fatalf("Setup: Document = %v", err)
	}
	if _, err = a.Next(seam.PageInfo{}); asError(t, err).Code != forgeapi.CodeAnswerMismatch {
		t.Fatalf("Next on a position stating no verdict = %v, want %s", err, forgeapi.CodeAnswerMismatch)
	}
	if got := log.arms(forgeapi.CodeAnswerMismatch); len(got) != 1 || got[0] != "graphql" {
		t.Errorf("the refusal was recorded on %v, want the graphql arm once", got)
	}
}

// armLog keeps the transport arm of each record by its code.
type armLog struct {
	mu   sync.Mutex
	seen map[string][]string
}

func (l *armLog) Enabled(context.Context, slog.Level) bool { return true }

func (l *armLog) Handle(_ context.Context, r slog.Record) error {
	var code, arm string
	r.Attrs(func(a slog.Attr) bool {
		switch a.Key {
		case "code":
			code = a.Value.String()
		case "transport":
			arm = a.Value.String()
		}
		return true
	})
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.seen == nil {
		l.seen = map[string][]string{}
	}
	l.seen[code] = append(l.seen[code], arm)
	return nil
}

func (l *armLog) WithAttrs([]slog.Attr) slog.Handler { return l }

func (l *armLog) WithGroup(string) slog.Handler { return l }

func (l *armLog) arms(code string) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.seen[code]
}
