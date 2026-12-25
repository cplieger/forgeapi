module github.com/cplieger/forgeapi/connect

go 1.27.5

replace github.com/cplieger/forgeapi/v3 => ../

require (
	github.com/cplieger/forgeapi/v3 v3.0.0-00010101000000-000000000000
	github.com/cplieger/go/api v1.0.0-dev.2
	github.com/cplieger/go/core v1.0.0-dev.1
)

require (
	github.com/cplieger/go/outbound v1.0.0-dev.1 // indirect
	golang.org/x/net v0.65.0 // indirect
	golang.org/x/text v0.45.0 // indirect
)
