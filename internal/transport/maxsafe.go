package transport

import "github.com/cplieger/go/core/jsonx"

// MaxSafeInteger is the largest integer every JSON reader holds exactly, jsonx's
// own, which the packages outside internal/ reach here because they name no
// dependency.
const MaxSafeInteger = jsonx.MaxSafeInteger
