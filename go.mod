module github.com/cplieger/forgeapi/v3

go 1.27.5

require (
	github.com/cplieger/go/filesafe v1.3.0-dev.19
	github.com/cplieger/go/httpcache/v2 v2.0.0-dev.1
	github.com/cplieger/go/httpclient/v2 v2.0.0-dev.32
	github.com/cplieger/go/jsonx/v2 v2.0.0-dev.3
	github.com/cplieger/go/masked v1.1.0-dev.3
	github.com/cplieger/go/sealed/v2 v2.0.0-dev.16
	github.com/cplieger/go/ssrf/v2 v2.0.0-dev.16
	github.com/cplieger/go/textsafe v1.2.0-dev.3
	github.com/cplieger/go/urlform v1.3.0-dev.2
)

require (
	github.com/cplieger/go/proxyrule v1.0.0-dev.1 // indirect
	github.com/cplieger/go/slogx v1.2.0-dev.6 // indirect
	golang.org/x/net v0.65.0 // indirect
	golang.org/x/text v0.45.0 // indirect
)

// Withdrawn: test versions of a rewrite that was taken back on 25 December 2026. Use v3.0.0-dev.111 or newer.
retract [v3.0.0-dev.103, v3.0.0-dev.109]
