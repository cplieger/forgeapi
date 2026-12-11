package creds

import (
	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/go/masked"
)

// acquisition is the only [forgeapi.Acquisition] a client reads: the root
// admits it by this package's path and this type's name, so renaming either
// ends every client of this package's sources. Its fields are unexported and
// newAcquisition is its only builder, so no other package pairs a token with
// a source's facts.
type acquisition struct {
	token masked.Secret
	facts forgeapi.SourceFacts
}

// newAcquisition is called only by this package's sources, with the token and
// facts their own mint, signing or store read produced.
func newAcquisition(token masked.Secret, facts forgeapi.SourceFacts) acquisition {
	return acquisition{token: token, facts: facts}
}

func (a acquisition) Token() masked.Secret { return a.token }

func (a acquisition) Facts() forgeapi.SourceFacts { return a.facts }

var _ forgeapi.Acquisition = acquisition{}
