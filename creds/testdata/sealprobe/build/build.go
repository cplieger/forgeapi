// Package build names the acquisition the client admits and its builder from
// outside package creds, which must not compile.
package build

import "github.com/cplieger/forgeapi/v3/creds"

var (
	_ = creds.acquisition{}
	_ = creds.newAcquisition
)
