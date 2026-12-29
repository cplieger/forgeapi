module github.com/cplieger/forgeapi/v3

go 1.27.5

require (
	github.com/cplieger/go/core v1.0.0-dev.4
	github.com/cplieger/go/httpcache/v2 v2.0.0-dev.2.0.20261229214931-15c125ec7a63
	github.com/cplieger/go/httpclient/v2 v2.0.0-dev.44.0.20261229214931-15c125ec7a63
	github.com/cplieger/go/ssrf/v2 v2.0.0-dev.26.0.20261229214931-15c125ec7a63
)

require (
	github.com/cplieger/go/keyenc v1.4.0-dev.4 // indirect
	github.com/cplieger/go/proxyrule v1.0.0-dev.3.0.20261229100147-febf90da4901 // indirect
	golang.org/x/net v0.65.0 // indirect
	golang.org/x/text v0.45.0 // indirect
)

// Withdrawn: test versions of a rewrite that was taken back on 25 December 2026. Use v3.0.0-dev.111 or newer.
retract [v3.0.0-dev.103, v3.0.0-dev.109]
