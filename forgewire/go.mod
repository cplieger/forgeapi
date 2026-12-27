module github.com/cplieger/forgeapi/forgewire

go 1.27.5

require (
	github.com/cplieger/forgeapi/v3 v3.0.0-dev.118
	github.com/cplieger/go/apptest v1.0.0-dev.22
	github.com/cplieger/go/errcode v1.0.0-dev.9
	github.com/cplieger/go/httpwire v1.0.0-dev.90
	github.com/cplieger/go/jsonx/v2 v2.0.0-dev.2
	github.com/cplieger/go/masked v1.1.0-dev.3
	github.com/cplieger/go/sealed/v2 v2.0.0-dev.16
	github.com/cplieger/go/wiregen/v3 v3.0.0-dev.81
)

require (
	github.com/cplieger/go/filesafe v1.3.0-dev.20 // indirect
	github.com/cplieger/go/health/v2 v2.1.0-dev.17 // indirect
	github.com/cplieger/go/httpcache v1.2.0-dev.20 // indirect
	github.com/cplieger/go/httpclient/v2 v2.0.0-dev.32 // indirect
	github.com/cplieger/go/httpserver/v3 v3.0.0-dev.70 // indirect
	github.com/cplieger/go/proxyrule v1.0.0-dev.1 // indirect
	github.com/cplieger/go/slogx v1.2.0-dev.7 // indirect
	github.com/cplieger/go/sse/v3 v3.0.0-dev.44 // indirect
	github.com/cplieger/go/ssrf/v2 v2.0.0-dev.21 // indirect
	github.com/cplieger/go/textsafe v1.2.0-dev.3 // indirect
	github.com/cplieger/go/urlform v1.3.0-dev.3 // indirect
	golang.org/x/mod v0.44.0 // indirect
	golang.org/x/net v0.65.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/text v0.45.0 // indirect
	golang.org/x/tools v0.54.0 // indirect
)

// Withdrawn: test versions of a rewrite that was taken back on 25 December 2026. Use v1.0.0-dev.56 or newer.
retract [v1.0.0-dev.53, v1.0.0-dev.55]
