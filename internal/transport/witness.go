package transport

import (
	"context"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/codes"
)

// The states of a connection's family witness ([Options.Witness]).
const (
	witnessNone int32 = iota
	witnessPending
	witnessHeld
	witnessMissing
)

// witnessFirst is the state a connection starts in: pending its first
// answer where it names a witness header.
func witnessFirst(header string) int32 {
	if header == "" {
		return witnessNone
	}
	return witnessPending
}

// witnessed holds the connection to its family's witness header: the first
// answer must carry it, else that answer, and every answer still in flight
// after it, answers [codes.FamilyMismatch].
func (c *Conn) witnessed(ctx context.Context, req *Request, resp *Response, started time.Time) *Failure {
	switch c.witness.Load() {
	case witnessNone, witnessHeld:
		return nil
	case witnessPending:
		if resp.Header.Get(c.witnessHeader) != "" {
			c.witness.CompareAndSwap(witnessPending, witnessHeld)
		} else {
			c.witness.CompareAndSwap(witnessPending, witnessMissing)
		}
	}
	if c.witness.Load() == witnessHeld {
		return nil
	}
	fe := c.answered(req.Op, codes.FamilyMismatch, codes.KindUnsupported, resp, own(c.mismatchText()))
	fe.Retryable = false
	c.log(ctx, req, ExchangeOf(req), resp.Status, fe.Code, fe.DiagID, fe.Kind, resp, started, fe.Message, false)
	return fe
}

// unwitnessed refuses, with nothing sent, every request after an answer
// lacked the witness.
func (c *Conn) unwitnessed(req *Request) *Failure {
	if c.witness.Load() != witnessMissing {
		return nil
	}
	fe := c.fail(req.Op, codes.FamilyMismatch, codes.KindUnsupported, 0, own(c.mismatchText()))
	fe.Retryable = false
	return fe
}

func (c *Conn) mismatchText() string {
	return "the instance's answer carried no " + c.witnessHeader + " header, which the connection's family sends on every answer"
}
