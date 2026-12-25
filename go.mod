module github.com/cplieger/forgeapi/v3

go 1.27.5

require (
	github.com/cplieger/go/core v1.0.0-dev.1
	github.com/cplieger/go/outbound v1.0.0-dev.0
)

require (
	golang.org/x/net v0.65.0 // indirect
	golang.org/x/text v0.45.0 // indirect
)

replace github.com/cplieger/go/outbound => ../goref/outbound
