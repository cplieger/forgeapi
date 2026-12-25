package creds

import (
	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/link"
	"github.com/cplieger/forgeapi/v3/internal/transport"
	"github.com/cplieger/go/masked"
)

// acquisition is the only [forgeapi.Acquisition] a client reads: the root
// admits it by this package's path and this type's name, so renaming either
// ends every client of this package's sources. Its fields are unexported and
// newAcquisition is its only builder, so no other package pairs a token with
// a source's facts.
type acquisition struct {
	token masked.Secret
	// app is the App JWT transport of the [AppSource] that minted token, nil
	// from every other source.
	app   *transport.Conn
	facts forgeapi.SourceFacts
	// appJWT is set by [AppJWTSource] alone: token is the App's own JWT.
	appJWT bool
}

// newAcquisition is called only by this package's sources, with the token and
// facts their own mint, signing or store read produced.
func newAcquisition(token masked.Secret, facts forgeapi.SourceFacts) acquisition {
	return acquisition{token: token, facts: facts}
}

// newJWTAcquisition is newAcquisition for [AppJWTSource] alone: token is the
// App's own JWT. It is a function, not a method, so no exported type's method
// set carries the acquisition type out of this package.
func newJWTAcquisition(jwt masked.Secret, facts forgeapi.SourceFacts) acquisition {
	a := newAcquisition(jwt, facts)
	a.appJWT = true
	return a
}

func (a acquisition) Token() masked.Secret { return a.token }

func (a acquisition) Facts() forgeapi.SourceFacts { return a.facts }

// AppWire is [link.AppWired]'s: the transport no package outside this module
// can name, which signs a fresh App JWT for each request it sends.
func (a acquisition) AppWire() *transport.Conn { return a.app }

// AppJWT is [link.AppJWTSealed]'s: whether token is a GitHub App's own JWT,
// which a git credential helper never hands over.
func (a acquisition) AppJWT() bool { return a.appJWT }

var (
	_ forgeapi.Acquisition = acquisition{}
	_ link.AppWired        = acquisition{}
	_ link.AppJWTSealed    = acquisition{}
)
