package transport

import "strings"

// quotedForTest builds a Quoted from a test's own literal, which no library
// code may do: only the quoter makes one there.
func quotedForTest(text string) Quoted { return Quoted{text: text} }

// quotedJoin is qs read as text and joined with a space, "" for none.
func quotedJoin(qs []Quoted) string { return strings.Join(Quotes(qs), " ") }
